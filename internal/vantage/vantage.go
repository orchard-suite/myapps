// Package vantage files a signed-in person's ask about a service offering,
// or their report about an app, as a request in a Vantage hub, and lists
// the requests they filed. My Apps signs in to the hub as a module
// app, with an app-only token its issuer grants for a client assertion
// read from a file, and files the request through the hub's event door
// for the person the front door signed in. A browser never names them.
package vantage

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
)

// callTimeout bounds one call to the hub or the issuer.
const callTimeout = 8 * time.Second

// maxAnswer bounds what is read of one answer.
const maxAnswer = 1 << 20

// requestFiled is the one event type the hub's door takes.
const requestFiled = "vantage.request.filed"

// The outcomes of a call, as OnCall hears them.
const (
	OutcomeOK      = "ok"
	OutcomeRefused = "refused"
	OutcomeFailed  = "failed"
)

// ErrUnknownAsker is the hub holding no person by the asker's address.
var ErrUnknownAsker = errors.New("vantage holds no person by that address")

// Ask is one person's ask about one offering.
type Ask struct {
	// Asker is the signed-in person's address, from the front door.
	Asker string
	Title string
	Body  string
	// Kind and Scope are where the request is filed.
	Kind, Scope string
	// Offering is the offering's key, and Way how the person asks: ask_us
	// or talk_to_us. Both ride as the request's labels, when set; a report
	// about an app has neither.
	Offering, Way string
}

// Config is where the hub is and how My Apps signs in to it.
type Config struct {
	// URL is the hub's base, such as https://vantage.example.com.
	URL string
	// TokenURL is the issuer's token endpoint, ClientID My Apps' client
	// there, and Scope the hub's scope, such as api://<hub>/.default.
	TokenURL, ClientID, Scope string
	// AssertionFile holds the client assertion, such as a workload's
	// federated token. It is read on every sign-in, so a rotated one works
	// without a restart.
	AssertionFile string
}

// Client files requests in one hub as My Apps.
type Client struct {
	cfg    Config
	http   *http.Client
	tracer trace.Tracer
	onCall func(ctx context.Context, operation, outcome string)
	now    func() time.Time

	mu      sync.Mutex
	token   string
	expires time.Time
}

// New checks the config. onCall hears each call's operation (token or
// file) and outcome; nil hears nothing.
func New(cfg Config, onCall func(ctx context.Context, operation, outcome string)) (*Client, error) {
	cfg.URL = strings.TrimRight(strings.TrimSpace(cfg.URL), "/")
	for name, raw := range map[string]string{"VANTAGE_URL": cfg.URL, "VANTAGE_TOKEN_URL": cfg.TokenURL} {
		if u, err := url.Parse(raw); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return nil, fmt.Errorf("%s must be an absolute URL", name)
		}
	}
	if cfg.ClientID == "" || cfg.Scope == "" || cfg.AssertionFile == "" {
		return nil, errors.New("VANTAGE_CLIENT_ID, VANTAGE_SCOPE, and VANTAGE_ASSERTION_FILE must all be set")
	}
	if onCall == nil {
		onCall = func(context.Context, string, string) {}
	}
	return &Client{cfg: cfg, http: &http.Client{Timeout: callTimeout}, tracer: otel.Tracer("myapps/vantage"), onCall: onCall, now: time.Now}, nil
}

// File files the ask as a request and answers its key. The same ask sent
// twice files one request: the event's id is drawn from the ask.
func (c *Client) File(ctx context.Context, a Ask) (string, error) {
	token, err := c.signIn(ctx)
	if err != nil {
		return "", err
	}
	data := map[string]any{
		"title": a.Title,
		"scope": a.Scope,
		"asker": a.Asker,
		"kind":  a.Kind,
	}
	if a.Offering != "" || a.Way != "" {
		data["labels"] = map[string]string{"offering": a.Offering, "way": a.Way}
	}
	if a.Body != "" {
		data["body"] = a.Body
	}
	event := map[string]any{
		"specversion":     "1.0",
		"id":              eventID(a),
		"source":          "app:" + c.cfg.ClientID,
		"type":            requestFiled,
		"time":            c.now().UTC().Format(time.RFC3339),
		"datacontenttype": "application/json",
		"data":            data,
	}
	var out struct {
		Key string `json:"key"`
	}
	if err := c.call(ctx, "file", http.MethodPost, c.cfg.URL+"/api/v1/events", token, event, &out); err != nil {
		return "", err
	}
	return out.Key, nil
}

// eventID is the ask's own id: the same person, offering, and words give
// the same id, so a second press of Send files nothing more.
func eventID(a Ask) string {
	sum := sha256.Sum256([]byte(strings.Join([]string{a.Asker, a.Kind, a.Scope, a.Offering, a.Way, a.Title, a.Body}, "\x00")))
	return "myapps-" + hex.EncodeToString(sum[:16])
}

// signIn answers a token from the issuer, kept until a minute before it
// lapses.
func (c *Client) signIn(ctx context.Context) (token string, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.token != "" && c.now().Before(c.expires) {
		return c.token, nil
	}
	outcome := OutcomeFailed
	defer func() { c.onCall(ctx, "token", outcome) }()
	assertion, err := readFile(c.cfg.AssertionFile)
	if err != nil {
		return "", fmt.Errorf("vantage token: reading the assertion file: %w", err)
	}
	form := url.Values{
		"grant_type":            {"client_credentials"},
		"client_id":             {c.cfg.ClientID},
		"scope":                 {c.cfg.Scope},
		"client_assertion_type": {"urn:ietf:params:oauth:client-assertion-type:jwt-bearer"},
		"client_assertion":      {assertion},
	}
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.cfg.TokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", errors.New("vantage token: the request could not be made")
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	res, err := c.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("vantage token: %w", withoutAddress(err))
	}
	defer res.Body.Close()
	var got struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	raw, _ := io.ReadAll(io.LimitReader(res.Body, maxAnswer))
	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("vantage token: the issuer answered %d", res.StatusCode)
	}
	if err := json.Unmarshal(raw, &got); err != nil || got.AccessToken == "" {
		return "", errors.New("vantage token: the issuer's answer held no token")
	}
	c.token = got.AccessToken
	c.expires = c.now().Add(time.Duration(max(got.ExpiresIn-60, 0)) * time.Second)
	outcome = OutcomeOK
	return c.token, nil
}

// call makes one call as its own client span; a body is sent as an event.
// The span and every error name the operation and never the person.
func (c *Client) call(ctx context.Context, operation, method, target, token string, body, out any) (err error) {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	ctx, span := c.tracer.Start(ctx, "vantage "+operation, trace.WithSpanKind(trace.SpanKindClient), trace.WithAttributes(attribute.String("http.request.method", method)))
	outcome := OutcomeFailed
	defer func() {
		if err != nil {
			span.SetStatus(codes.Error, outcome)
		}
		span.SetAttributes(attribute.String("outcome", outcome))
		span.End()
		c.onCall(ctx, operation, outcome)
	}()
	var payload io.Reader
	if body != nil {
		enc, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("vantage %s: %w", operation, err)
		}
		payload = bytes.NewReader(enc)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, payload)
	if err != nil {
		return fmt.Errorf("vantage %s: the request could not be made", operation)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/cloudevents+json")
	}
	otel.GetTextMapPropagator().Inject(ctx, propagation.HeaderCarrier(req.Header))
	res, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("vantage %s: %w", operation, withoutAddress(err))
	}
	defer res.Body.Close()
	span.SetAttributes(attribute.Int("http.response.status_code", res.StatusCode))
	answer, err := io.ReadAll(io.LimitReader(res.Body, maxAnswer))
	if err != nil {
		return fmt.Errorf("vantage %s: reading the answer: %w", operation, withoutAddress(err))
	}
	if res.StatusCode >= 200 && res.StatusCode < 300 {
		if err := json.Unmarshal(answer, out); err != nil {
			return fmt.Errorf("vantage %s: the answer was not what the hub promises: %w", operation, err)
		}
		outcome = OutcomeOK
		return nil
	}
	if res.StatusCode == http.StatusUnauthorized {
		// The token lapsed or was revoked early: sign in again next time.
		c.mu.Lock()
		c.token = ""
		c.mu.Unlock()
	}
	if res.StatusCode == http.StatusUnprocessableEntity {
		outcome = OutcomeRefused
		return ErrUnknownAsker
	}
	var said struct {
		Error string `json:"error"`
	}
	_ = json.Unmarshal(answer, &said)
	// The hub's words name kinds, scopes, and labels: the estate's setup,
	// for the log, never the person's to read.
	return fmt.Errorf("vantage %s: the hub answered %d: %s", operation, res.StatusCode, said.Error)
}

// withoutAddress is a transport error without the address it was calling.
func withoutAddress(err error) error {
	if u, ok := errors.AsType[*url.Error](err); ok {
		return u.Err
	}
	return err
}

// readFile is a file's text, trimmed; an empty file is an error.
func readFile(path string) (string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	text := strings.TrimSpace(string(raw))
	if text == "" {
		return "", errors.New("the file is empty")
	}
	return text, nil
}
