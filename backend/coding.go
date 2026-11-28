package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

func codingOwner(owner string) bool { return owner == os.Getenv("CODING_OWNER_ID") }

func codingSpool() string { return os.Getenv("CODING_SPOOL") }
func codingRepos() []string {
	repos := []string{}
	for _, repo := range strings.Split(os.Getenv("CODING_REPOSITORIES"), ",") {
		repo = strings.ToLower(strings.TrimSpace(repo))
		if validRepo(repo) {
			repos = append(repos, repo)
		}
	}
	return repos
}
func allowedCodingRepo(repo string) bool { return containsFold(codingRepos(), repo) }
func (a *app) codingInfo(w http.ResponseWriter, r *http.Request) {
	_, codex := exec.LookPath("codex")
	_, claude := exec.LookPath("claude")
	repos := []string{}
	enabled := codingOwner(uid(r)) && codingSpool() != ""
	if enabled {
		repos = codingRepos()
	}
	encode(w, 200, map[string]any{"enabled": enabled, "repositories": repos, "codexCli": codex == nil, "claudeCli": claude == nil})
}

func atomicFile(path string, payload []byte) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".publish-")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if _, err = file.Write(payload); err != nil {
		_ = file.Close()
		return err
	}
	if err = file.Sync(); err != nil {
		_ = file.Close()
		return err
	}
	if err = file.Close(); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}
func (a *app) executeCoding(ctx context.Context, j job, r runRecord) (effect, string, error) {
	spool := codingSpool()
	if spool == "" || !codingOwner(r.Owner) || !allowedCodingRepo(r.Payload.Repository) {
		return effect{result: map[string]any{"error": "Coding runner or repository unavailable"}}, "failed", nil
	}
	dir := filepath.Join(spool, r.ID)
	if err := os.Mkdir(dir, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return effect{}, "", err
	}
	var started time.Time
	if err := a.db.QueryRow(ctx, `SELECT coalesce(started_at,now()) FROM runs WHERE owner=$1 AND id=$2`, r.Owner, r.ID).Scan(&started); err != nil {
		return effect{}, "", err
	}
	deadline := started.Add(time.Duration(r.Payload.Minutes) * time.Minute)
	payload, err := json.Marshal(map[string]any{"id": r.ID, "action": r.Payload, "deadline": deadline})
	if err != nil {
		return effect{}, "", err
	}
	if err = atomicFile(filepath.Join(dir, "request.json"), payload); err != nil {
		return effect{}, "", err
	}
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	var seq int
	if err = a.db.QueryRow(ctx, `SELECT count(*) FROM run_events WHERE owner=$1 AND run=$2 AND stage='provider'`, r.Owner, r.ID).Scan(&seq); err != nil {
		return effect{}, "", err
	}
	for {
		var state string
		if err := a.db.QueryRow(ctx, `SELECT state FROM runs WHERE owner=$1 AND id=$2`, r.Owner, r.ID).Scan(&state); err != nil {
			return effect{}, "", err
		}
		if state == "cancelled" || time.Now().After(deadline) {
			if err = atomicFile(filepath.Join(dir, "cancel"), nil); err != nil {
				return effect{}, "", err
			}
			if state == "cancelled" {
				return effect{result: map[string]any{"summary": "Cancellation sent to runner"}}, "cancelled", nil
			}
			return effect{result: map[string]any{"error": "Coding session exceeded its time limit"}}, "uncertain", nil
		}
		events, e := os.Open(filepath.Join(dir, "events.ndjson"))
		if e == nil {
			log, readErr := readBounded(events, 1<<20)
			_ = events.Close()
			if readErr != nil {
				return effect{}, "", readErr
			}
			lines := strings.Split(string(log), "\n")
			for _, line := range lines[min(seq, len(lines)-1) : len(lines)-1] {
				if !json.Valid([]byte(line)) {
					return effect{}, "", errors.New("invalid coding event")
				}
				if _, err = a.db.Exec(ctx, `INSERT INTO run_events(owner,run,stage,data) VALUES($1,$2,'provider',$3)`, r.Owner, r.ID, line); err != nil {
					return effect{}, "", err
				}
				seq++
			}
		} else if !errors.Is(e, os.ErrNotExist) {
			return effect{}, "", e
		}
		result, e := os.Open(filepath.Join(dir, "result.json"))
		if e == nil {
			b, err := readBounded(result, 1<<20)
			_ = result.Close()
			if err != nil {
				return effect{}, "", err
			}
			var value struct {
				Status string
				Result map[string]any
			}
			if err = json.Unmarshal(b, &value); err != nil {
				return effect{}, "", errors.New("invalid coding result")
			}
			switch value.Status {
			case "observed", "failed", "uncertain", "cancelled":
				return effect{ref: r.ID, result: value.Result}, value.Status, nil
			}
			return effect{}, "", fmt.Errorf("invalid coding outcome")
		} else if !errors.Is(e, os.ErrNotExist) {
			return effect{}, "", e
		}
		select {
		case <-ctx.Done():
			return effect{}, "", ctx.Err()
		case <-ticker.C:
		}
	}
}
