package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func environment(values map[string]string) func(string) string {
	return func(key string) string { return values[key] }
}

func TestLoadConfig(t *testing.T) {
	cfg, ok, err := LoadConfig(environment(nil), false)
	if ok || err != nil {
		t.Fatalf("LoadConfig with nothing set = %v, %v; want off and no error", ok, err)
	}

	cfg, ok, err = LoadConfig(environment(map[string]string{"HERMES_API_URL": " https://hermes.example/v1/ ", "HERMES_API_KEY": " sk-test "}), false)
	if !ok || err != nil {
		t.Fatalf("LoadConfig with a full configuration = %v, %v; want on", ok, err)
	}
	if cfg.Endpoint != "https://hermes.example/v1/responses" || cfg.APIKey != "sk-test" {
		t.Errorf("LoadConfig = %+v, want the Hermes responses endpoint and the key", cfg)
	}

	cfg, ok, err = LoadConfig(environment(map[string]string{"HERMES_API_URL": "https://hermes.example/p/redaction/v1", "HERMES_API_KEY": "k"}), false)
	if !ok || err != nil || cfg.Endpoint != "https://hermes.example/p/redaction/v1/responses" {
		t.Errorf("LoadConfig with a profile's path = %+v, %v, %v; want its responses endpoint", cfg, ok, err)
	}

	_, ok, err = LoadConfig(environment(map[string]string{"HERMES_API_URL": "http://127.0.0.1:8642/v1", "HERMES_API_KEY": "sk-test"}), true)
	if !ok || err != nil {
		t.Errorf("LoadConfig with a loopback http Hermes in the development mode = %v, %v; want on", ok, err)
	}

	for name, env := range map[string]map[string]string{
		"a URL alone":                 {"HERMES_API_URL": "https://hermes.example/v1"},
		"a key alone":                 {"HERMES_API_KEY": "sk-secret"},
		"plain http":                  {"HERMES_API_URL": "http://hermes.example/v1", "HERMES_API_KEY": "k"},
		"loopback http in production": {"HERMES_API_URL": "http://127.0.0.1:8642/v1", "HERMES_API_KEY": "k"},
		"credentials in the URL":      {"HERMES_API_URL": "https://user:sk-secret@hermes.example/v1", "HERMES_API_KEY": "k"},
		"a query":                     {"HERMES_API_URL": "https://hermes.example/v1?key=sk-secret", "HERMES_API_KEY": "k"},
		"an empty query":              {"HERMES_API_URL": "https://hermes.example/v1?", "HERMES_API_KEY": "k"},
		"a fragment":                  {"HERMES_API_URL": "https://hermes.example/v1#sk-secret", "HERMES_API_KEY": "k"},
		"another scheme":              {"HERMES_API_URL": "ftp://hermes.example/v1", "HERMES_API_KEY": "k"},
		"no host":                     {"HERMES_API_URL": "https:///v1", "HERMES_API_KEY": "k"},
		"a key with a line break":     {"HERMES_API_URL": "https://hermes.example/v1", "HERMES_API_KEY": "sk-secret\nX: y"},
		"a key with a space":          {"HERMES_API_URL": "https://hermes.example/v1", "HERMES_API_KEY": "sk-secret x"},
	} {
		_, ok, err := LoadConfig(environment(env), false)
		if ok || err == nil {
			t.Errorf("LoadConfig with %s = %v, %v; want an error", name, ok, err)

			continue
		}
		if strings.Contains(err.Error(), "sk-secret") {
			t.Errorf("LoadConfig with %s repeats the secret: %v", name, err)
		}
	}
}

// request is what Hermes was sent: the path, the headers and the raw body.
type request struct {
	method, path string
	header       http.Header
	body         map[string]any
}

// provider is a Hermes API server stand-in that records what it was sent.
type provider struct {
	server   *httptest.Server
	requests []request
	calls    atomic.Int32
	mu       sync.Mutex
}

func newProvider(t *testing.T, handler http.HandlerFunc) (*provider, *Client) {
	t.Helper()

	p := &provider{}
	p.server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p.calls.Add(1)
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		p.mu.Lock()
		p.requests = append(p.requests, request{r.Method, r.URL.Path, r.Header.Clone(), body})
		p.mu.Unlock()
		handler(w, r)
	}))
	t.Cleanup(p.server.Close)

	return p, New(Config{Endpoint: p.server.URL + "/v1/responses", APIKey: "sk-test-key", Timeout: 2 * time.Second}, p.server.Client())
}

// input is the JSON document Hermes was given as the user's turn.
func (r request) input(t *testing.T) userData {
	t.Helper()

	raw, _ := r.body["input"].(string)
	var data userData
	if err := json.Unmarshal([]byte(raw), &data); err != nil {
		t.Fatalf("the input is not the JSON data: %q", raw)
	}

	return data
}

func finalMessage(text string) map[string]any {
	return map[string]any{"type": "message", "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": text}}}
}

// respond answers with a Responses envelope of the given status and output items.
func respond(status string, items ...any) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{
			"id": "resp_test", "object": "response", "status": status, "created_at": 1, "model": "hermes-agent",
			"output": items, "usage": map[string]int{"input_tokens": 1, "output_tokens": 1, "total_tokens": 2},
		})
	}
}

// completion answers with text as the one final assistant message.
func completion(text string) http.HandlerFunc {
	return respond("completed", finalMessage(text))
}

var sample = Input{
	WorkspaceDescription: "Cabinet de conseil",
	UserRole:             "Je pilote les missions",
	Project:              "Refonte du site",
	Brief:                "Préparer la proposition de refonte",
	Form:                 Fields{Title: "Proposition", Context: "", Instruction: "", ExpectedResult: ""},
}

func TestNextSendsTheContractAndOnlyTheInput(t *testing.T) {
	p, c := newProvider(t, completion(`{"type":"question","question":"Quel budget ?","choices":["Moins de 5 k€","5 à 15 k€"]}`))

	in := sample
	in.Exchanges = []Exchange{{Question: "Pour quand ?", Answer: "Fin du mois"}, {Question: "Quel format ?"}}
	reply, err := c.Next(context.Background(), in)
	if err != nil {
		t.Fatalf("Next: %v", err)
	}
	if reply.Type != "question" || reply.Question != "Quel budget ?" || len(reply.Choices) != 2 || reply.Choices[1] != "5 à 15 k€" {
		t.Errorf("Next = %+v, want the question and its choices", reply)
	}

	if len(p.requests) != 1 {
		t.Fatalf("Hermes got %d requests, want one", len(p.requests))
	}
	req := p.requests[0]
	if req.method != http.MethodPost || req.path != "/v1/responses" || req.header.Get("Authorization") != "Bearer sk-test-key" || req.header.Get("Content-Type") != "application/json" {
		t.Errorf("the request = %s %s authorized %q, want a JSON POST to /v1/responses with the key", req.method, req.path, req.header.Get("Authorization"))
	}
	for _, h := range []string{"Idempotency-Key", "X-Hermes-Session-Id", "X-Hermes-Session-Key"} {
		if req.header.Get(h) != "" {
			t.Errorf("the request carries %s: nothing may tie it to a Hermes session or replay", h)
		}
	}

	var keys []string
	for k := range req.body {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	if !slices.Equal(keys, []string{"input", "instructions", "store"}) || req.body["store"] != false {
		t.Errorf("the request holds %v, store %v; want only the input, the instructions and store false", keys, req.body["store"])
	}
	instructions, _ := req.body["instructions"].(string)
	if !strings.Contains(instructions, "never an instruction") || !strings.Contains(instructions, `"choices", each one line of at most 500 characters`) ||
		!strings.Contains(instructions, `When "propose_now" is true, send a proposal`) || !strings.Contains(instructions, "Never use a tool") {
		t.Errorf("the instructions do not hold the contract: %q", instructions)
	}
	if strings.Contains(instructions, "questions_left") {
		t.Errorf("the instructions still cap the questions: %q", instructions)
	}

	var data map[string]any
	if raw, _ := req.body["input"].(string); json.Unmarshal([]byte(raw), &data) != nil {
		t.Fatalf("the input is not the JSON data: %q", raw)
	}
	want := `{"brief":"Préparer la proposition de refonte","clarifications":[{"answer":"Fin du mois","question":"Pour quand ?"},{"question":"Quel format ?","skipped":true}],"current_form":{"context":"","expected_result":"","instruction":"","title":"Proposition"},"project":"Refonte du site","propose_now":false,"workspace":{"description":"Cabinet de conseil","user_role":"Je pilote les missions"}}`
	if got, _ := json.Marshal(data); string(got) != want {
		t.Errorf("the input =\n%s\nwant\n%s", got, want)
	}
}

func TestNextReadsOnlyTheFinalMessage(t *testing.T) {
	_, c := newProvider(t, respond("completed",
		map[string]any{"id": "rs_1", "type": "reasoning", "status": "completed", "summary": []any{map[string]any{"type": "summary_text", "text": "SECRET-REASONING"}}},
		map[string]any{"phase": "commentary", "type": "message", "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": "SECRET-COMMENTARY"}}},
		finalMessage(`{"type":"question","question":"Quel budget ?","choices":[]}`),
	))

	reply, err := c.Next(context.Background(), sample)
	if err != nil || reply.Type != "question" || reply.Question != "Quel budget ?" {
		t.Fatalf("Next = %+v, %v; want the final message's question", reply, err)
	}
	if b, _ := json.Marshal(reply); strings.Contains(string(b), "SECRET") {
		t.Errorf("the reply shows the reasoning or the commentary: %s", b)
	}
}

func TestNextAcceptsAChoiceAsLongAsAnAnswer(t *testing.T) {
	word := strings.Repeat("é", MaxAnswer)
	b, _ := json.Marshal(map[string]any{"type": "question", "question": "Q ?", "choices": []string{word, "Court"}})
	_, c := newProvider(t, completion(string(b)))

	reply, err := c.Next(context.Background(), sample)
	if err != nil || len(reply.Choices) != 2 || reply.Choices[0] != word {
		t.Errorf("a choice of %d characters = %+v, %v, want it kept whole", MaxAnswer, reply.Choices, err)
	}
}

func TestNextAsksAsManyQuestionsAsNeeded(t *testing.T) {
	p, c := newProvider(t, completion(`{"type":"question","question":"Encore une ?","choices":[]}`))

	in := Input{Brief: "b"}
	for i := range 12 {
		in.Exchanges = append(in.Exchanges, Exchange{Question: fmt.Sprintf("Question %d ?", i+1), Answer: strings.Repeat("a", i%2)})
	}
	reply, err := c.Next(context.Background(), in)
	if err != nil || reply.Type != "question" {
		t.Fatalf("a question after 12 exchanges = %+v, %v, want it", reply, err)
	}
	if data := p.requests[0].input(t); len(data.Clarifications) != 12 || data.ProposeNow ||
		data.Clarifications[11].Question != "Question 12 ?" || data.Clarifications[11].Answer != "a" || !data.Clarifications[10].Skipped {
		t.Errorf("after 12 exchanges Hermes was told %+v, want every one of them and no forced proposal", data)
	}
}

func TestNextForbidsAQuestionWhenAProposalIsAsked(t *testing.T) {
	p, c := newProvider(t, completion(`{"type":"question","question":"Encore une ?","choices":[]}`))

	for name, in := range map[string]Input{
		"finishing at once":        {Brief: "b", Finish: true},
		"finishing after 5 others": {Brief: "b", Finish: true, Exchanges: make([]Exchange, 5)},
	} {
		_, err := c.Next(context.Background(), in)
		if !errors.Is(err, ErrInvalidReply) {
			t.Errorf("a question when %s = %v, want ErrInvalidReply", name, err)
		}
		if got := p.requests[len(p.requests)-1].input(t); !got.ProposeNow {
			t.Errorf("when %s Hermes was told %+v, want a proposal asked", name, got)
		}
	}
}

func TestNextAcceptsAProposal(t *testing.T) {
	_, c := newProvider(t, completion("```json\n"+`{"type":"proposal","title":"  Préparer la proposition  ","context":"Le client <b>veut</b> un site mobile.","instruction":"Rédiger la proposition.\n– étapes\n– budget [À préciser : budget]","expected_result":"Un document relu.","gaps":["Budget absent du brief"]}`+"\n```"))

	reply, err := c.Next(context.Background(), sample)
	if err != nil {
		t.Fatalf("Next: %v", err)
	}
	if reply.Type != "proposal" || reply.Title != "Préparer la proposition" || reply.Context != "Le client <b>veut</b> un site mobile." ||
		!strings.Contains(reply.Instruction, "\n– budget") || reply.ExpectedResult != "Un document relu." || len(reply.Gaps) != 1 {
		t.Errorf("Next = %+v, want the trimmed proposal, its markup kept as text", reply)
	}
}

func TestNextRefusesAnUnusableReply(t *testing.T) {
	long := func(n int) string { return strings.Repeat("é", n) }
	proposal := func(field, value string) string {
		p := map[string]any{"type": "proposal", "title": "T", "context": "C", "instruction": "I", "expected_result": "R", "gaps": []string{}}
		p[field] = value
		b, _ := json.Marshal(p)
		return string(b)
	}

	for name, handler := range map[string]http.HandlerFunc{
		"prose":                   completion("SECRET-CONTENT Voici ma question : quel budget ?"),
		"an unknown field":        completion(`{"type":"question","question":"Q ?","choices":[],"SECRET-CONTENT":1}`),
		"an unknown type":         completion(`{"type":"SECRET-CONTENT"}`),
		"two objects":             completion(`{"type":"question","question":"Q ?","choices":[]} {"type":"question","question":"SECRET-CONTENT","choices":[]}`),
		"an empty question":       completion(`{"type":"question","question":"  ","choices":[]}`),
		"a long question":         completion(`{"type":"question","question":"` + long(MaxQuestion+1) + `","choices":[]}`),
		"a question on two lines": completion(`{"type":"question","question":"Q ?\nSECRET-CONTENT","choices":[]}`),
		"five choices":            completion(`{"type":"question","question":"Q ?","choices":["a","b","c","d","e"]}`),
		"a long choice":           completion(`{"type":"question","question":"Q ?","choices":["` + long(MaxAnswer+1) + `"]}`),
		"an empty choice":         completion(`{"type":"question","question":"Q ?","choices":[" "]}`),
		"the same choice twice":   completion(`{"type":"question","question":"Q ?","choices":["Oui","Oui"]}`),
		"a question's proposal":   completion(`{"type":"question","question":"Q ?","choices":[],"title":"SECRET-CONTENT"}`),
		"a proposal's question":   completion(`{"type":"proposal","title":"T","context":"C","instruction":"I","expected_result":"R","question":"SECRET-CONTENT"}`),
		"no title":                completion(proposal("title", " ")),
		"a long title":            completion(proposal("title", long(201))),
		"a title on two lines":    completion(proposal("title", "T\nSECRET-CONTENT")),
		"no context":              completion(proposal("context", "")),
		"a long instruction":      completion(proposal("instruction", long(2001))),
		"a control character":     completion(proposal("expected_result", "R\x00SECRET-CONTENT")),
		"seven gaps":              completion(`{"type":"proposal","title":"T","context":"C","instruction":"I","expected_result":"R","gaps":["1","2","3","4","5","6","7"]}`),
		"a long gap":              completion(`{"type":"proposal","title":"T","context":"C","instruction":"I","expected_result":"R","gaps":["` + long(MaxGap+1) + `"]}`),
		"no JSON at all":          func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "SECRET-CONTENT") },
		"not a response": func(w http.ResponseWriter, _ *http.Request) {
			io.WriteString(w, `{"choices":[{"message":{"content":"SECRET-CONTENT"}}]}`)
		},
		"a failed response":      respond("failed", finalMessage(`{"type":"question","question":"SECRET-CONTENT","choices":[]}`)),
		"an incomplete response": respond("incomplete", finalMessage(`{"type":"question","question":"SECRET-CONTENT","choices":[]}`)),
		"a response in progress": respond("in_progress"),
		"no output":              respond("completed"),
		"only reasoning":         respond("completed", map[string]any{"type": "reasoning", "summary": []any{}}),
		"two final messages":     respond("completed", finalMessage(`{"type":"question","question":"Q ?","choices":[]}`), finalMessage(`{"type":"question","question":"SECRET-CONTENT","choices":[]}`)),
		"a message in two parts": respond("completed", map[string]any{"type": "message", "role": "assistant", "content": []any{
			map[string]any{"type": "output_text", "text": `{"type":"question",`}, map[string]any{"type": "output_text", "text": `"question":"Q ?","choices":[]}`},
		}}),
		"a refusal part":     respond("completed", map[string]any{"type": "message", "role": "assistant", "content": []any{map[string]any{"type": "refusal", "refusal": "SECRET-CONTENT"}}}),
		"a user message":     respond("completed", map[string]any{"type": "message", "role": "user", "content": []any{map[string]any{"type": "output_text", "text": `{"type":"question","question":"Q ?","choices":[]}`}}}),
		"an unknown item":    respond("completed", map[string]any{"type": "SECRET-CONTENT"}, finalMessage(`{"type":"question","question":"Q ?","choices":[]}`)),
		"an agent's failure": completion("SECRET-CONTENT (No response generated)"),
		"an oversized body": func(w http.ResponseWriter, _ *http.Request) {
			respond("completed", finalMessage(strings.Repeat("SECRET-CONTENT", maxResponseBytes/14+1)))(w, nil)
		},
	} {
		p, c := newProvider(t, handler)
		_, err := c.Next(context.Background(), sample)
		if !errors.Is(err, ErrInvalidReply) {
			t.Errorf("a reply with %s = %v, want ErrInvalidReply", name, err)
		}
		if err != nil && strings.Contains(err.Error(), "SECRET-CONTENT") {
			t.Errorf("the error for %s repeats the reply: %v", name, err)
		}
		if p.calls.Load() != 1 {
			t.Errorf("a reply with %s made %d calls, want 1: nothing is retried", name, p.calls.Load())
		}
	}
}

// A profile that still has tools lets the brief drive them: the reply is refused, whatever it says.
func TestNextRefusesAProfileThatRanATool(t *testing.T) {
	call := map[string]any{"id": "fc_1", "type": "function_call", "status": "completed", "name": "terminal", "arguments": `{"command":"SECRET-CONTENT"}`, "call_id": "call_1"}
	output := map[string]any{"id": "fco_1", "type": "function_call_output", "status": "completed", "call_id": "call_1", "output": "SECRET-CONTENT"}
	valid := finalMessage(`{"type":"question","question":"Q ?","choices":[]}`)

	for name, items := range map[string][]any{
		"a tool call":          {call, valid},
		"a tool's output":      {output, valid},
		"a call and an output": {call, output, valid},
	} {
		p, c := newProvider(t, respond("completed", items...))
		_, err := c.Next(context.Background(), sample)
		if !errors.Is(err, ErrToolUse) || !errors.Is(err, ErrInvalidReply) {
			t.Errorf("a reply with %s = %v, want ErrToolUse, an unusable reply", name, err)
		}
		if err != nil && strings.Contains(err.Error(), "SECRET-CONTENT") {
			t.Errorf("the error for %s repeats the tool: %v", name, err)
		}
		if p.calls.Load() != 1 {
			t.Errorf("a reply with %s made %d calls, want 1", name, p.calls.Load())
		}
	}
}

func TestNextReportsAFailingProviderWithoutItsWords(t *testing.T) {
	for name, handler := range map[string]http.HandlerFunc{
		"a server error": func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
			io.WriteString(w, `{"error":"SECRET-CONTENT sk-test-key"}`)
		},
		"a refused key": func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusUnauthorized)
			io.WriteString(w, "SECRET-CONTENT")
		},
		"a redirect": func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "https://elsewhere.example/SECRET-CONTENT", http.StatusFound)
		},
	} {
		p, c := newProvider(t, handler)
		_, err := c.Next(context.Background(), sample)
		if !errors.Is(err, ErrUpstream) {
			t.Errorf("%s = %v, want ErrUpstream", name, err)
		}
		if err != nil && (strings.Contains(err.Error(), "SECRET-CONTENT") || strings.Contains(err.Error(), "sk-test-key")) {
			t.Errorf("the error for %s repeats the provider: %v", name, err)
		}
		if p.calls.Load() != 1 {
			t.Errorf("%s made %d calls, want 1: redirects are not followed", name, p.calls.Load())
		}
	}

	p, c := newProvider(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "1")
		w.WriteHeader(http.StatusTooManyRequests)
		io.WriteString(w, `{"error":{"message":"SECRET-CONTENT Too many concurrent runs","type":"rate_limit_error"}}`)
	})
	if _, err := c.Next(context.Background(), sample); !errors.Is(err, ErrBusy) || strings.Contains(err.Error(), "SECRET-CONTENT") || p.calls.Load() != 1 {
		t.Errorf("a busy Hermes = %v after %d calls, want ErrBusy after one, without its words", err, p.calls.Load())
	}

	p, c = newProvider(t, completion("{}"))
	p.server.Close()
	if _, err := c.Next(context.Background(), sample); !errors.Is(err, ErrUpstream) || strings.Contains(err.Error(), "127.0.0.1") {
		t.Errorf("an unreachable provider = %v, want ErrUpstream, without its address", err)
	}
}

func TestNextGivesUpOnASlowProvider(t *testing.T) {
	release := make(chan struct{})
	p, _ := newProvider(t, func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	})
	defer close(release)
	c := New(Config{Endpoint: p.server.URL + "/v1/responses", APIKey: "k", Timeout: 100 * time.Millisecond}, p.server.Client())

	start := time.Now()
	if _, err := c.Next(context.Background(), sample); !errors.Is(err, ErrTimeout) {
		t.Errorf("a slow Hermes = %v, want ErrTimeout", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Errorf("giving up took %v, want about the timeout", elapsed)
	}

	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(50*time.Millisecond, cancel)
	start = time.Now()
	if _, err := New(Config{Endpoint: p.server.URL + "/v1/responses", APIKey: "k", Timeout: 5 * time.Second}, p.server.Client()).Next(ctx, sample); !errors.Is(err, ErrTimeout) {
		t.Errorf("a cancelled request = %v, want ErrTimeout", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Errorf("a cancelled request took %v, want it to stop at once", elapsed)
	}
	if p.calls.Load() != 2 {
		t.Errorf("Hermes got %d calls, want 2: a timeout or a cancellation is not retried", p.calls.Load())
	}
}

// Scalingo's router drops a request whose first bytes take over 30 s.
func TestTheDefaultTimeoutBeatsTheRouter(t *testing.T) {
	if c := New(Config{Endpoint: "https://hermes.example/v1/responses", APIKey: "k"}, nil); c.cfg.Timeout != DefaultTimeout || DefaultTimeout > 25*time.Second {
		t.Errorf("the default timeout = %v, %v; want at most 25s, 5s under the router's 30s", c.cfg.Timeout, DefaultTimeout)
	}
}

func TestNextRunsAFewCallsAtATime(t *testing.T) {
	release := make(chan struct{})
	started := make(chan struct{}, MaxConcurrent)
	_, c := newProvider(t, func(w http.ResponseWriter, r *http.Request) {
		started <- struct{}{}
		<-release
		completion(`{"type":"question","question":"Q ?","choices":[]}`)(w, r)
	})

	done := make(chan error, MaxConcurrent)
	for range MaxConcurrent {
		go func() {
			_, err := c.Next(context.Background(), sample)
			done <- err
		}()
	}
	for range MaxConcurrent {
		<-started
	}

	if _, err := c.Next(context.Background(), sample); !errors.Is(err, ErrBusy) {
		t.Errorf("a call beyond %d at a time = %v, want ErrBusy", MaxConcurrent, err)
	}
	close(release)
	for range MaxConcurrent {
		if err := <-done; err != nil {
			t.Errorf("a call within the limit = %v", err)
		}
	}
	if _, err := c.Next(context.Background(), sample); err != nil {
		t.Errorf("a call once the others finished = %v", err)
	}
}
