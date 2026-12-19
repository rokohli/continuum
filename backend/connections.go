package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

const gmailRead = "https://www.googleapis.com/auth/gmail.readonly"
const gmailCompose = "https://www.googleapis.com/auth/gmail.compose"
const gmailSend = "https://www.googleapis.com/auth/gmail.send"
const calendarRead = "https://www.googleapis.com/auth/calendar.readonly"
const calendarWrite = "https://www.googleapis.com/auth/calendar.events"

var errProviderReconnect = errors.New("reconnect required")

type oauthSpec struct{ id, secret, authorize, token, scopes string }

func spec(p string, write bool) oauthSpec {
	if p == "github" {
		return oauthSpec{os.Getenv("GITHUB_CLIENT_ID"), os.Getenv("GITHUB_CLIENT_SECRET"), "https://github.com/login/oauth/authorize", "https://github.com/login/oauth/access_token", ""}
	}
	if p != "gmail" && p != "calendar" {
		return oauthSpec{}
	}
	prefix := strings.ToUpper(p)
	scope, extra := gmailRead, gmailSend+" "+gmailCompose
	if p == "calendar" {
		scope, extra = calendarRead, calendarWrite
	}
	if write {
		scope += " " + extra
	}
	return oauthSpec{env(prefix+"_CLIENT_ID", os.Getenv("GOOGLE_CLIENT_ID")), env(prefix+"_CLIENT_SECRET", os.Getenv("GOOGLE_CLIENT_SECRET")), "https://accounts.google.com/o/oauth2/v2/auth", "https://oauth2.googleapis.com/token", scope}
}

type token struct {
	Access    string    `json:"access_token"`
	Refresh   string    `json:"refresh_token"`
	Scopes    string    `json:"scope"`
	ExpiresIn int64     `json:"expires_in"`
	Expiry    time.Time `json:"expiry"`
}
type connectionConfig struct {
	Selected     []string        `json:"selected"`
	Exclude      []string        `json:"exclude"`
	HistoryDays  int             `json:"historyDays"`
	WriteFolders map[string]bool `json:"writeFolders,omitempty"`
	WriteGrant   string          `json:"writeGrant,omitempty"`
	HostSync     bool            `json:"hostSync,omitempty"`
}
type connection struct {
	ID, Owner, Provider, Account, Status, Scopes string
	Credential                                   []byte
	Config                                       connectionConfig
	Cursor                                       map[string]string
}

func (a *app) loadConnection(ctx context.Context, owner, id string) (connection, error) {
	c := connection{Owner: owner}
	var config, cursor []byte
	err := a.db.QueryRow(ctx, `SELECT id,provider,account,status,scopes,credential,config,cursor FROM connections WHERE owner=$1 AND id=$2`, owner, id).
		Scan(&c.ID, &c.Provider, &c.Account, &c.Status, &c.Scopes, &c.Credential, &config, &cursor)
	if err == nil {
		err = json.Unmarshal(config, &c.Config)
	}
	if err == nil {
		err = json.Unmarshal(cursor, &c.Cursor)
	}
	if c.Cursor == nil {
		c.Cursor = map[string]string{}
	}
	if c.Config.HistoryDays == 0 {
		c.Config.HistoryDays = 60
	}
	return c, err
}

func callbackURL(a *app, provider string) string {
	return a.apiOrigin + "/api/oauth/" + provider + "/callback"
}
func (a *app) oauthStart(w http.ResponseWriter, r *http.Request) {
	provider := r.PathValue("provider")
	var body struct{ Write bool }
	if !decode(w, r, &body) {
		return
	}
	cfg := spec(provider, body.Write)
	if cfg.id == "" || cfg.secret == "" {
		fail(w, 409, "Configure this provider’s OAuth application in .env")
		return
	}
	state, verifier := randomToken(), randomToken()
	_, err := a.db.Exec(r.Context(), `INSERT INTO oauth_states VALUES($1,$2,$3,$4,$5,now()+interval '10 minutes')`, digest([]byte(state)), sessionHash(r), provider, verifier, body.Write)
	if err != nil {
		internal(w, err)
		return
	}
	hash := sha256.Sum256([]byte(verifier))
	q := url.Values{"client_id": {cfg.id}, "redirect_uri": {callbackURL(a, provider)}, "state": {state},
		"code_challenge": {base64.RawURLEncoding.EncodeToString(hash[:])}, "code_challenge_method": {"S256"}}
	if provider != "github" {
		q.Set("scope", cfg.scopes)
		q.Set("response_type", "code")
		q.Set("access_type", "offline")
		q.Set("prompt", "consent")
		if body.Write {
			q.Set("include_granted_scopes", "true")
		}
	}
	encode(w, 200, map[string]string{"url": cfg.authorize + "?" + q.Encode()})
}
func (a *app) oauthCallback(w http.ResponseWriter, r *http.Request) {
	ctx, owner, provider := r.Context(), uid(r), r.PathValue("provider")
	var verifier string
	var write bool
	err := a.db.QueryRow(ctx, `DELETE FROM oauth_states WHERE state_hash=$1 AND session_hash=$2 AND provider=$3 AND expires_at>now() RETURNING verifier,scope_write`,
		digest([]byte(r.URL.Query().Get("state"))), sessionHash(r), provider).Scan(&verifier, &write)
	if err != nil {
		fail(w, 400, "Invalid or expired authorization")
		return
	}
	if r.URL.Query().Get("code") == "" {
		http.Redirect(w, r, a.origin+"/?view=connections&oauth=denied", 303)
		return
	}
	cfg := spec(provider, write)
	t, err := a.exchange(ctx, cfg, url.Values{"grant_type": {"authorization_code"}, "code": {r.URL.Query().Get("code")}, "redirect_uri": {callbackURL(a, provider)}, "code_verifier": {verifier}})
	if err != nil {
		http.Redirect(w, r, a.origin+"/?view=connections&oauth=exchange-failed", 303)
		return
	}
	var account string
	switch provider {
	case "gmail":
		var p struct{ EmailAddress string }
		err = a.providerRequest(ctx, t.Access, "GET", gmailBase+"/profile", nil, &p)
		account = p.EmailAddress
	case "calendar":
		var p struct{ ID string }
		err = a.providerRequest(ctx, t.Access, "GET", calendarBase+"/calendars/primary", nil, &p)
		account = p.ID
	case "github":
		var p struct{ Login string }
		err = a.providerRequest(ctx, t.Access, "GET", ghBase+"/user", nil, &p)
		account = p.Login
	}
	if err != nil || account == "" {
		http.Redirect(w, r, a.origin+"/?view=connections&oauth=identity-failed", 303)
		return
	}
	if provider == "github" {
		t.Scopes = "GitHub App installation permissions"
	} else {
		for _, scope := range strings.Fields(cfg.scopes) {
			if !hasScope(t.Scopes, scope) {
				http.Redirect(w, r, a.origin+"/?view=connections&oauth=missing-permissions", 303)
				return
			}
		}
	}
	tx, err := a.db.Begin(ctx)
	if err != nil {
		internal(w, err)
		return
	}
	defer tx.Rollback(ctx)
	if err = lockOwner(ctx, tx, owner); err != nil {
		internal(w, err)
		return
	}
	var oldAccount string
	var old []byte
	var busy bool
	err = tx.QueryRow(ctx, `SELECT c.account,c.credential,EXISTS(SELECT 1 FROM runs WHERE owner=$1 AND connection=c.id AND state='executing') OR
 EXISTS(SELECT 1 FROM jobs WHERE owner=$1 AND target=c.id AND active AND lease_until>now()) FROM connections c WHERE owner=$1 AND provider=$2 FOR UPDATE`, owner, provider).Scan(&oldAccount, &old, &busy)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		internal(w, err)
		return
	}
	if busy || (oldAccount != "" && oldAccount != account) {
		http.Redirect(w, r, a.origin+"/?view=connections&oauth=account-conflict", 303)
		return
	}
	binding := owner + ":" + provider
	if t.Refresh == "" && oldAccount == account && len(old) > 0 {
		if raw, e := a.unseal(old, binding); e == nil {
			var previous token
			if json.Unmarshal(raw, &previous) == nil {
				t.Refresh = previous.Refresh
			}
		}
	}
	raw, _ := json.Marshal(t)
	if _, err = tx.Exec(ctx, `UPDATE jobs j SET available_at=now(),attempts=0,error=''
 FROM connections c WHERE (c.owner,c.id)=(j.owner,j.target) AND c.owner=$1 AND c.provider=$2
 AND j.kind='sync' AND j.active AND j.available_at>now()
 AND (j.lease_until IS NULL OR j.lease_until<=now())
 AND (c.error=$3 OR c.error LIKE 'provider returned HTTP 401%')`, owner, provider, errProviderReconnect.Error()); err != nil {
		internal(w, err)
		return
	}
	_, err = tx.Exec(ctx, `INSERT INTO connections(owner,provider,account,credential,scopes) VALUES($1,$2,$3,$4,$5) ON CONFLICT(owner,provider)
 DO UPDATE SET account=excluded.account,credential=excluded.credential,scopes=excluded.scopes,status='connected',error='',next_sync=now()`, owner, provider, account, a.seal(raw, binding), t.Scopes)
	if err == nil {
		_, err = tx.Exec(ctx, `INSERT INTO audit(owner,event) VALUES($1,$2)`, owner, "Connected "+provider)
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		internal(w, err)
		return
	}
	http.Redirect(w, r, a.origin+"/?view=connections&oauth=connected", 303)
}
func lockOwner(ctx context.Context, tx pgx.Tx, owner string) error {
	var id string
	return tx.QueryRow(ctx, "SELECT id FROM users WHERE id=$1 FOR UPDATE", owner).Scan(&id)
}
func (a *app) exchange(ctx context.Context, cfg oauthSpec, form url.Values) (token, error) {
	form.Set("client_id", cfg.id)
	form.Set("client_secret", cfg.secret)
	var value struct {
		token
		Error string `json:"error"`
	}
	req, err := http.NewRequestWithContext(ctx, "POST", cfg.token, strings.NewReader(form.Encode()))
	if err != nil {
		return token{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	if err = a.do(req, &value); err != nil {
		var upstream upstreamError
		if form.Get("grant_type") == "refresh_token" && errors.As(err, &upstream) && rejectedRefresh(upstream.reason) {
			return token{}, errProviderReconnect
		}
		return token{}, err
	}
	if value.Access == "" {
		if form.Get("grant_type") == "refresh_token" && rejectedRefresh(value.Error) {
			return token{}, errProviderReconnect
		}
		return token{}, errors.New("authorization rejected")
	}
	if value.ExpiresIn > 0 {
		value.Expiry = time.Now().Add(time.Duration(value.ExpiresIn) * time.Second)
	}
	return value.token, nil
}
func rejectedRefresh(code string) bool {
	switch code {
	case "invalid_grant", "bad_refresh_token", "expired_token":
		return true
	}
	return false
}

func hasScope(granted, wanted string) bool {
	for _, s := range strings.Fields(granted) {
		if s == wanted {
			return true
		}
	}
	return false
}
func (a *app) access(ctx context.Context, c connection) (string, error) {
	if c.Status != "connected" {
		return "", errors.New("connection disconnected")
	}
	raw, err := a.unseal(c.Credential, c.Owner+":"+c.Provider)
	if err != nil {
		return "", err
	}
	var t token
	if err = json.Unmarshal(raw, &t); err != nil {
		return "", err
	}
	if t.Expiry.IsZero() || time.Until(t.Expiry) > time.Minute {
		return t.Access, nil
	}
	tx, err := a.db.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)
	var current []byte
	if err = tx.QueryRow(ctx, `SELECT credential FROM connections WHERE owner=$1 AND id=$2 AND account=$3 AND status='connected' FOR UPDATE`, c.Owner, c.ID, c.Account).Scan(&current); err != nil {
		return "", err
	}
	raw, err = a.unseal(current, c.Owner+":"+c.Provider)
	if err != nil {
		return "", err
	}
	if err = json.Unmarshal(raw, &t); err != nil {
		return "", err
	}
	if t.Expiry.IsZero() || time.Until(t.Expiry) > time.Minute {
		return t.Access, nil
	}
	if t.Refresh == "" {
		return "", errProviderReconnect
	}
	fresh, err := a.exchange(ctx, spec(c.Provider, false), url.Values{"grant_type": {"refresh_token"}, "refresh_token": {t.Refresh}})
	if err != nil {
		return "", err
	}
	if fresh.Refresh == "" {
		fresh.Refresh = t.Refresh
	}
	if fresh.Scopes == "" {
		fresh.Scopes = t.Scopes
	}
	raw, _ = json.Marshal(fresh)
	if _, err = tx.Exec(ctx, `UPDATE connections SET credential=$3,scopes=$4 WHERE owner=$1 AND id=$2`, c.Owner, c.ID, a.seal(raw, c.Owner+":"+c.Provider), fresh.Scopes); err != nil {
		return "", err
	}
	return fresh.Access, tx.Commit(ctx)
}

const gmailQuotaWindow = 65 * time.Second

type upstreamError struct {
	status  int
	retryAt time.Time
	reason  string
}

func (e upstreamError) Error() string {
	message := fmt.Sprintf("provider returned HTTP %d", e.status)
	if e.reason != "" {
		message += " (" + e.reason + ")"
	}
	return message
}
func isHTTP(err error, status int) bool {
	var e upstreamError
	return errors.As(err, &e) && e.status == status
}
func (a *app) do(req *http.Request, out any) error {
	return requestJSON(a.client, req, out)
}

func requestJSON(client *http.Client, req *http.Request, out any) error {
	res, err := client.Do(req)
	if err != nil {
		return errors.New("provider request unavailable")
	}
	defer res.Body.Close()
	return decodeProviderResponse(res, out)
}

func decodeProviderResponse(res *http.Response, out any) error {
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		wait := time.Time{}
		if d, e := time.ParseDuration(res.Header.Get("Retry-After") + "s"); e == nil {
			wait = time.Now().Add(d)
		} else if t, e := http.ParseTime(res.Header.Get("Retry-After")); e == nil {
			wait = t
		}
		if wait.IsZero() && (res.StatusCode == 403 || res.StatusCode == 429) && res.Header.Get("X-RateLimit-Remaining") == "0" {
			var epoch int64
			_, _ = fmt.Sscan(res.Header.Get("X-RateLimit-Reset"), &epoch)
			if epoch > 0 {
				wait = time.Unix(epoch, 0)
			}
		}
		reason := ""
		if res.StatusCode == http.StatusBadRequest && res.Request != nil &&
			(res.Request.URL.Hostname() == "oauth2.googleapis.com" || res.Request.URL.Hostname() == "github.com" && res.Request.URL.Path == "/login/oauth/access_token") {
			var detail struct{ Error string }
			if json.NewDecoder(io.LimitReader(res.Body, 8192)).Decode(&detail) == nil && rejectedRefresh(detail.Error) {
				reason = detail.Error
			}
		}
		if res.StatusCode == http.StatusForbidden && res.Request != nil && res.Request.URL.Hostname() == "gmail.googleapis.com" {
			var detail struct {
				Error struct{ Errors []struct{ Reason string } }
			}
			if json.NewDecoder(io.LimitReader(res.Body, 8192)).Decode(&detail) == nil {
				for _, item := range detail.Error.Errors {
					switch item.Reason {
					case "userRateLimitExceeded", "rateLimitExceeded":
						reason = item.Reason
						window := time.Now().Add(gmailQuotaWindow)
						if wait.Before(window) {
							wait = window
						}
					case "dailyLimitExceeded", "domainPolicy", "insufficientPermissions":
						if reason == "" {
							reason = item.Reason
						}
					}
				}
			}
		}
		return upstreamError{status: res.StatusCode, retryAt: wait, reason: reason}
	}
	if out == nil {
		_, err := io.Copy(io.Discard, io.LimitReader(res.Body, 8192))
		return err
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 12<<20)).Decode(out); err != nil {
		return errors.New("invalid provider JSON")
	}
	return nil
}
func (a *app) providerRequest(ctx context.Context, access, method, endpoint string, input, out any) error {
	req, err := providerHTTP(ctx, access, method, endpoint, input)
	if err != nil {
		return err
	}
	return a.do(req, out)
}
func providerHTTP(ctx context.Context, access, method, endpoint string, input any) (*http.Request, error) {
	var body io.Reader
	if input != nil {
		raw, err := json.Marshal(input)
		if err != nil {
			return nil, err
		}
		body = strings.NewReader(string(raw))
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+access)
	req.Header.Set("Accept", "application/json")
	if input != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if strings.HasPrefix(endpoint, ghBase+"/") {
		req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	}
	return req, nil
}
func (a *app) conditionalGet(ctx context.Context, token, endpoint, etag string, out any) (string, bool, error) {
	req, err := providerHTTP(ctx, token, "GET", endpoint, nil)
	if err != nil {
		return "", false, err
	}
	if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}
	res, err := a.client.Do(req)
	if err != nil {
		return "", false, errors.New("provider request unavailable")
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusNotModified {
		return etag, false, nil
	}
	err = decodeProviderResponse(res, out)
	return res.Header.Get("ETag"), true, err
}

func (a *app) connections(w http.ResponseWriter, r *http.Request) {
	a.query(w, r, `SELECT coalesce(jsonb_agg((to_jsonb(c)-'owner'-'credential'-'cursor') || jsonb_build_object(
 'sync_state',CASE WHEN c.provider='demo' OR c.status<>'connected' THEN NULL
 WHEN j.lease_until>now() THEN 'syncing' WHEN j.available_at>now() THEN 'retrying'
 WHEN j.id IS NOT NULL OR c.next_sync<=now() THEN 'queued' ELSE 'scheduled' END,
 'sync_at',coalesce(j.available_at,c.next_sync),
 'initial_indexing',c.last_sync IS NULL OR c.provider='gmail' AND coalesce(c.cursor->>'backfillPage','')<>'',
 'needs_reconnect',c.error='reconnect required' OR c.error LIKE 'provider returned HTTP 401%')
 ORDER BY c.provider),'[]')
 FROM connections c LEFT JOIN jobs j ON (j.owner,j.target)=(c.owner,c.id) AND j.kind='sync' AND j.active
 WHERE c.owner=$1 AND c.provider NOT IN('chatgpt','claude','codex','claude-code','cursor','grok','antigravity','continuum')`, uid(r))
}

var repoRE = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)

func validRepo(name string) bool {
	if len(name) > 220 || !repoRE.MatchString(name) {
		return false
	}
	for _, p := range strings.Split(name, "/") {
		if p == "." || p == ".." {
			return false
		}
	}
	return true
}
func (a *app) configureConnection(w http.ResponseWriter, r *http.Request) {
	var p connectionConfig
	if !decode(w, r, &p) {
		return
	}
	if len(p.Selected) > 30 || len(p.Exclude) > 30 || p.HistoryDays < 1 || p.HistoryDays > 365 {
		fail(w, 400, "Invalid source settings")
		return
	}
	ctx, owner, id := r.Context(), uid(r), sqlID(r)
	c, err := a.loadConnection(ctx, owner, id)
	if errors.Is(err, pgx.ErrNoRows) || (c.Status == "import" || c.Provider == "files") {
		fail(w, 404, "Connection not found")
		return
	}
	if err != nil {
		internal(w, err)
		return
	}
	seen := map[string]bool{}
	for i, v := range p.Selected {
		v = strings.TrimSpace(v)
		if c.Provider == "github" {
			v = strings.ToLower(v)
		}
		if len(v) > 240 || v == "" || strings.ContainsAny(v, "/\\\r\n\x00") && c.Provider != "github" || c.Provider == "github" && !validRepo(v) || seen[v] {
			fail(w, 400, "Invalid source selector")
			return
		}
		p.Selected[i] = v
		seen[v] = true
	}
	for _, v := range p.Exclude {
		if len(v) > 200 || strings.ContainsAny(v, "\r\n\x00") {
			fail(w, 400, "Invalid exclusion")
			return
		}
	}
	tx, err := a.db.Begin(ctx)
	if err != nil {
		internal(w, err)
		return
	}
	defer tx.Rollback(ctx)
	if err = lockOwner(ctx, tx, owner); err != nil {
		internal(w, err)
		return
	}
	var busy bool
	err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM jobs WHERE owner=$1 AND target=$2 AND active AND lease_until>now()) OR EXISTS(SELECT 1 FROM runs WHERE owner=$1 AND connection=$2 AND state='executing')`, owner, id).Scan(&busy)
	if err != nil {
		internal(w, err)
		return
	}
	if busy {
		fail(w, 409, "Wait for active work to finish")
		return
	}
	raw, _ := json.Marshal(p)
	if _, err = tx.Exec(ctx, `UPDATE connections SET config=$3,cursor='{}',next_sync=now() WHERE owner=$1 AND id=$2`, owner, id, raw); err == nil {
		_, err = tx.Exec(ctx, `DELETE FROM sources WHERE owner=$1 AND connection=$2 AND NOT suppressed AND
  (($5='github' AND coalesce(metadata->>'Repository','')<>ALL($3::text[])) OR
   ($5='calendar' AND coalesce(metadata->>'Calendar','')<>ALL(CASE WHEN cardinality($3::text[])=0 THEN ARRAY['primary'] ELSE $3 END)) OR
   EXISTS(SELECT 1 FROM unnest($4::text[]) AS term WHERE term<>'' AND strpos(lower(title||' '||body),lower(term))>0))`, owner, id, p.Selected, p.Exclude, c.Provider)
	}
	if err == nil {
		err = prune(ctx, tx, owner)
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		internal(w, err)
		return
	}
	encode(w, 200, p)
}
func (a *app) disconnect(w http.ResponseWriter, r *http.Request) {
	var p struct{ DeleteData bool }
	if !decode(w, r, &p) {
		return
	}
	ctx, owner, id := r.Context(), uid(r), sqlID(r)
	tx, err := a.db.Begin(ctx)
	if err != nil {
		internal(w, err)
		return
	}
	defer tx.Rollback(ctx)
	if err = lockOwner(ctx, tx, owner); err != nil {
		internal(w, err)
		return
	}
	var provider string
	var credential []byte
	var busy bool
	err = tx.QueryRow(ctx, `SELECT provider,credential,EXISTS(SELECT 1 FROM runs WHERE owner=$1 AND (connection=$2 OR source IN(SELECT id FROM sources WHERE owner=$1 AND connection=$2)) AND state='executing') FROM connections WHERE owner=$1 AND id=$2 AND provider NOT IN('chatgpt','claude','codex','claude-code','cursor','grok','antigravity','continuum') FOR UPDATE`, owner, id).Scan(&provider, &credential, &busy)
	if errors.Is(err, pgx.ErrNoRows) {
		fail(w, 404, "Connection not found")
		return
	}
	if err != nil {
		internal(w, err)
		return
	}
	if busy {
		fail(w, 409, "A provider action is executing")
		return
	}
	if provider == "files" && !p.DeleteData {
		fail(w, 400, "Revoking local folder access removes its indexed data. Pause indexing to keep the data.")
		return
	}
	if p.DeleteData {
		_, err = tx.Exec(ctx, `DELETE FROM connections WHERE owner=$1 AND id=$2`, owner, id)
		if err == nil {
			err = prune(ctx, tx, owner)
		}
	} else {
		_, err = tx.Exec(ctx, `UPDATE connections SET status='disconnected',credential=NULL,scopes='',error='' WHERE owner=$1 AND id=$2`, owner, id)
		if err == nil {
			_, err = tx.Exec(ctx, `UPDATE runs SET state='cancelled' WHERE owner=$1 AND connection=$2 AND state IN('approval','queued')`, owner, id)
		}
	}
	if err == nil {
		_, err = tx.Exec(ctx, `UPDATE proactive_monitor
 SET config=config||jsonb_build_object('sources',(config->'sources')-$2::text,
   'enabled',config->>'enabled'='true' AND jsonb_array_length(config->'sources')>1)
 WHERE owner=$1 AND config->'sources' ? $2::text`, owner, provider)
	}
	if err == nil {
		_, err = tx.Exec(ctx, `UPDATE jobs SET active=false,lease_token=NULL,lease_until=NULL WHERE owner=$1 AND (target=$2 OR (kind='run' AND NOT EXISTS(SELECT 1 FROM runs WHERE owner=$1 AND id=jobs.target AND state IN('queued','executing'))))`, owner, id)
	}
	if err == nil {
		_, err = tx.Exec(ctx, `INSERT INTO audit(owner,event) VALUES($1,$2)`, owner, "Disconnected "+provider)
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		internal(w, err)
		return
	}
	if provider == "gmail" || provider == "calendar" {
		raw, e := a.unseal(credential, owner+":"+provider)
		if e == nil {
			var t token
			if json.Unmarshal(raw, &t) == nil {
				value := t.Refresh
				if value == "" {
					value = t.Access
				}
				form := url.Values{"token": {value}}
				req, e := http.NewRequestWithContext(ctx, "POST", "https://oauth2.googleapis.com/revoke", strings.NewReader(form.Encode()))
				if e == nil {
					req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
					e = a.do(req, nil)
				}
				encode(w, 200, map[string]any{"disconnected": true, "revoked": e == nil})
				return
			}
		}
	}
	encode(w, 200, map[string]any{"disconnected": true, "revoked": false})
}
func (a *app) syncNow(w http.ResponseWriter, r *http.Request) {
	a.query(w, r, `WITH j AS(UPDATE connections SET next_sync=now(),error='' WHERE owner=$1 AND id=$2 AND provider<>'demo' AND status='connected' RETURNING id)
 SELECT to_jsonb(id) FROM j`, uid(r), sqlID(r))
}

func (a *app) cancelSync(w http.ResponseWriter, r *http.Request) {
	a.query(w, r, `WITH connection AS(UPDATE connections SET next_sync=now()+interval '20 minutes',error='' WHERE owner=$1 AND id=$2 AND status='connected' AND provider<>'demo' RETURNING id),
 cancelled AS(UPDATE jobs SET active=false,lease_token=NULL,lease_until=NULL,error='' WHERE owner=$1 AND kind='sync' AND target IN(SELECT id FROM connection) AND active)
 SELECT to_jsonb(id) FROM connection`, uid(r), sqlID(r))
}
