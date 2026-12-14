package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"slices"
	"time"
)

type hostedHomeStep struct {
	PayloadHash string
	Choice      homeChoice
	Tokens      *int
}

type homeCheckpoint struct {
	Started  time.Time
	ID       string
	Model    string
	ThreadID string
	Steps    []hostedHomeStep
}

func homeCheckpointBinding(owner string, in homeInput) string {
	return "hosted Home checkpoint:" + owner + ":" + in.RecentEntity + ":" + in.Thread + ":" + in.Project + ":" + digest([]byte(in.Title)) + ":" + digest([]byte(in.Message))
}

func (a *app) openHomeCheckpoint(owner string, cfg settings, in homeInput, now time.Time) (*homeCheckpoint, error) {
	if cfg.Inference != "cloud" || cfg.Model == "" {
		return nil, errors.New("Hosted reasoning requires a configured cloud model in Settings. You can continue with local reasoning.")
	}
	if in.Continuation == "" && in.CloudApproval == "" {
		return &homeCheckpoint{Started: now, ID: randomToken(), Model: cfg.Model}, nil
	}
	sealed, err := base64.RawURLEncoding.DecodeString(in.Continuation)
	if err != nil || len(sealed) > 30000 {
		return nil, errors.New("Start the hosted request again to review a fresh payload.")
	}
	var state homeCheckpoint
	raw, err := a.unseal(sealed, homeCheckpointBinding(owner, in))
	if err != nil || json.Unmarshal(raw, &state) != nil || state.Model != cfg.Model || len(state.Steps) > 5 || !now.Before(state.Started.Add(15*time.Minute)) {
		return nil, errors.New("This hosted review expired or changed. Start the request again to review a fresh payload.")
	}
	return &state, nil
}

func (a *app) hostedHomeInfer(ctx context.Context, owner string, cfg settings, in homeInput, state *homeCheckpoint, data map[string]any, step int) (homeChoice, *int, *homeReply, error) {
	var choice homeChoice
	messages, err := homeMessages(data)
	if err != nil {
		return choice, nil, nil, err
	}
	versions, _ := json.Marshal(in.disclosureVersions)
	round, _ := json.Marshal([]any{state.ID, step, digest(versions)})
	disclosure, approved := a.reviewModelDisclosure(owner, cfg.Model, in.CloudApproval, "Home reasoning", string(round), messages, 3500)
	if disclosure == nil {
		return choice, nil, nil, errors.New("The hosted model endpoint is unavailable. Try with local reasoning.")
	}
	payloadHash := digest([]byte(disclosure.Endpoint + "\n" + disclosure.Payload))
	if step < len(state.Steps) {
		prior := state.Steps[step]
		if prior.PayloadHash != payloadHash {
			return choice, nil, nil, errors.New("The context for an earlier hosted call changed. Start the request again with fresh context.")
		}
		return prior.Choice, prior.Tokens, nil, nil
	}
	if !approved {
		raw, _ := json.Marshal(state)
		continuation := base64.RawURLEncoding.EncodeToString(a.seal(raw, homeCheckpointBinding(owner, in)))
		return choice, nil, &homeReply{Disclosure: disclosure, Continuation: continuation}, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 18*time.Second)
	defer cancel()
	start := time.Now()
	id, err := a.reserveModelCall(ctx, owner, cfg, disclosure)
	if err != nil {
		return choice, nil, nil, errors.New("This hosted approval could not be used. Check the inference settings and start the request again.")
	}
	var response struct {
		Choices []struct {
			Message struct{ Content string }
			Finish  string `json:"finish_reason"`
		}
		Usage struct {
			Total *int `json:"total_tokens"`
		}
	}
	attempted, err := a.sendModelDisclosure(ctx, owner, cfg, disclosure, in.disclosureVersions, &response)
	switch {
	case !attempted:
		err = errors.New("The context or settings changed before sending. Start the request again to review the current payload.")
	case err != nil || len(response.Choices) == 0:
		err = errors.New("The hosted model did not finish this request. Start again or try local reasoning.")
	default:
		choice, err = parseHomeChoice(response.Choices[0].Message.Content, response.Choices[0].Finish)
	}
	if err == nil && !slices.Contains([]string{"search", "calculate", "answer", "clarify", "show", "open", "task", "plan"}, choice.Use) {
		err = errors.New("This request needs a Home capability available with local reasoning. Try the request locally.")
	}
	tokens := 0
	if response.Usage.Total != nil {
		tokens = *response.Usage.Total
	}
	if writeErr := a.recordModelCall(ctx, owner, id, tokens, start, attempted, err != nil); writeErr != nil && err == nil {
		err = errors.New("Home could not record hosted model usage. Start the request again.")
	}
	if err == nil && (choice.Use == "search" || choice.Use == "calculate") {
		read := homeChoice{Use: choice.Use, Query: choice.Query, Project: choice.Project, Provider: choice.Provider,
			Operation: choice.Operation, Left: choice.Left, Right: choice.Right, Present: choice.Present}
		raw, _ := json.Marshal(read)
		if len(raw) > 3000 {
			err = errors.New("The hosted model returned a read request that exceeds Home’s limits. Narrow the request and try again.")
		} else {
			choice = read
			state.Steps = append(state.Steps, hostedHomeStep{payloadHash, read, response.Usage.Total})
		}
	}
	return choice, response.Usage.Total, nil, err
}
