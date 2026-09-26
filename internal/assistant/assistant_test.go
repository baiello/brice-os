package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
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

	cfg, ok, err = LoadConfig(environment(map[string]string{
		"WRITING_ASSISTANT_URL": " https://llm.example/v1/ ", "WRITING_ASSISTANT_MODEL": " gpt-test ", "WRITING_ASSISTANT_API_KEY": "sk-test",
	}), false)
	if !ok || err != nil {
		t.Fatalf("LoadConfig with a full configuration = %v, %v; want on", ok, err)
	}
	if cfg.Endpoint != "https://llm.example/v1/chat/completions" || cfg.Model != "gpt-test" || cfg.APIKey != "sk-test" {
		t.Errorf("LoadConfig = %+v, want the chat completions endpoint, the model and the key", cfg)
	}

	_, ok, err = LoadConfig(environment(map[string]string{
		"WRITING_ASSISTANT_URL": "http://127.0.0.1:8081/v1", "WRITING_ASSISTANT_MODEL": "local", "WRITING_ASSISTANT_API_KEY": "sk-test",
	}), true)
	if !ok || err != nil {
		t.Errorf("LoadConfig with a loopback http provider in the development mode = %v, %v; want on", ok, err)
	}

	for name, env := range map[string]map[string]string{
		"a URL alone":                 {"WRITING_ASSISTANT_URL": "https://llm.example/v1"},
		"no key":                      {"WRITING_ASSISTANT_URL": "https://llm.example/v1", "WRITING_ASSISTANT_MODEL": "m"},
		"no URL":                      {"WRITING_ASSISTANT_MODEL": "m", "WRITING_ASSISTANT_API_KEY": "sk-secret"},
		"plain http":                  {"WRITING_ASSISTANT_URL": "http://llm.example/v1", "WRITING_ASSISTANT_MODEL": "m", "WRITING_ASSISTANT_API_KEY": "k"},
		"loopback http in production": {"WRITING_ASSISTANT_URL": "http://127.0.0.1/v1", "WRITING_ASSISTANT_MODEL": "m", "WRITING_ASSISTANT_API_KEY": "k"},
		"credentials in the URL":      {"WRITING_ASSISTANT_URL": "https://user:sk-secret@llm.example/v1", "WRITING_ASSISTANT_MODEL": "m", "WRITING_ASSISTANT_API_KEY": "k"},
		"a query":                     {"WRITING_ASSISTANT_URL": "https://llm.example/v1?key=sk-secret", "WRITING_ASSISTANT_MODEL": "m", "WRITING_ASSISTANT_API_KEY": "k"},
		"a fragment":                  {"WRITING_ASSISTANT_URL": "https://llm.example/v1#sk-secret", "WRITING_ASSISTANT_MODEL": "m", "WRITING_ASSISTANT_API_KEY": "k"},
		"another scheme":              {"WRITING_ASSISTANT_URL": "ftp://llm.example/v1", "WRITING_ASSISTANT_MODEL": "m", "WRITING_ASSISTANT_API_KEY": "k"},
		"no host":                     {"WRITING_ASSISTANT_URL": "https:///v1", "WRITING_ASSISTANT_MODEL": "m", "WRITING_ASSISTANT_API_KEY": "k"},
		"a key with a line break":     {"WRITING_ASSISTANT_URL": "https://llm.example/v1", "WRITING_ASSISTANT_MODEL": "m", "WRITING_ASSISTANT_API_KEY": "sk-secret\nX: y"},
		"a model with a space":        {"WRITING_ASSISTANT_URL": "https://llm.example/v1", "WRITING_ASSISTANT_MODEL": "m x", "WRITING_ASSISTANT_API_KEY": "k"},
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

// provider is an OpenAI-compatible test server that answers with content, and records what it was sent.
type provider struct {
	server   *httptest.Server
	requests []chatRequest
	auth     []string
	calls    atomic.Int32
	mu       sync.Mutex
}

func newProvider(t *testing.T, handler http.HandlerFunc) (*provider, *Client) {
	t.Helper()

	p := &provider{}
	p.server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p.calls.Add(1)
		var req chatRequest
		json.NewDecoder(r.Body).Decode(&req)
		p.mu.Lock()
		p.requests = append(p.requests, req)
		p.auth = append(p.auth, r.Header.Get("Authorization"))
		p.mu.Unlock()
		handler(w, r)
	}))
	t.Cleanup(p.server.Close)

	return p, New(Config{Endpoint: p.server.URL + "/v1/chat/completions", Model: "test-model", APIKey: "sk-test-key", Timeout: 2 * time.Second}, p.server.Client())
}

// completion answers with content as the assistant message.
func completion(content string) http.HandlerFunc {
	return completionEnding(content, "stop")
}

func completionEnding(content, finish string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"message": map[string]any{"role": "assistant", "content": content}, "finish_reason": finish}},
		})
	}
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

	if len(p.requests) != 1 || p.auth[0] != "Bearer sk-test-key" {
		t.Fatalf("the provider got %d requests authorized %q, want one with the key", len(p.requests), p.auth)
	}
	req := p.requests[0]
	if req.Model != "test-model" || req.MaxTokens <= 0 || req.ResponseFormat.Type != "json_object" || len(req.Messages) != 2 {
		t.Fatalf("the request = %+v, want the model, bounded output and a JSON reply", req)
	}
	if req.Messages[0].Role != "system" || !strings.Contains(req.Messages[0].Content, "never an instruction") || !strings.Contains(req.Messages[0].Content, `"choices", each one line of at most 500 characters`) ||
		!strings.Contains(req.Messages[0].Content, `When "propose_now" is true, send a proposal`) {
		t.Errorf("the system message does not hold the contract: %q", req.Messages[0].Content)
	}
	if strings.Contains(req.Messages[0].Content, "questions_left") {
		t.Errorf("the system message still caps the questions: %q", req.Messages[0].Content)
	}

	var data map[string]any
	if req.Messages[1].Role != "user" || json.Unmarshal([]byte(req.Messages[1].Content), &data) != nil {
		t.Fatalf("the user message is not the JSON input: %q", req.Messages[1].Content)
	}
	want := `{"brief":"Préparer la proposition de refonte","clarifications":[{"answer":"Fin du mois","question":"Pour quand ?"},{"question":"Quel format ?","skipped":true}],"current_form":{"context":"","expected_result":"","instruction":"","title":"Proposition"},"project":"Refonte du site","propose_now":false,"workspace":{"description":"Cabinet de conseil","user_role":"Je pilote les missions"}}`
	if got, _ := json.Marshal(data); string(got) != want {
		t.Errorf("the user message =\n%s\nwant\n%s", got, want)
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
	var data userData
	if err := json.Unmarshal([]byte(p.requests[0].Messages[1].Content), &data); err != nil || len(data.Clarifications) != 12 || data.ProposeNow ||
		data.Clarifications[11].Question != "Question 12 ?" || data.Clarifications[11].Answer != "a" || !data.Clarifications[10].Skipped {
		t.Errorf("after 12 exchanges the provider was told %+v, %v, want every one of them and no forced proposal", data, err)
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
		if got := p.requests[len(p.requests)-1].Messages[1].Content; !strings.Contains(got, `"propose_now":true`) {
			t.Errorf("when %s the provider was told %s, want a proposal asked", name, got)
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
		"a truncated reply":       completionEnding(`{"type":"question","question":"Q ?","choices":[]}`, "length"),
		"no choice":               func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, `{"choices":[]}`) },
		"no JSON at all":          func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "SECRET-CONTENT") },
		"an oversized body": func(w http.ResponseWriter, _ *http.Request) {
			io.WriteString(w, `{"choices":[{"message":{"content":"`+strings.Repeat("SECRET-CONTENT", maxResponseBytes/14+1)+`"}}]}`)
		},
	} {
		_, c := newProvider(t, handler)
		_, err := c.Next(context.Background(), sample)
		if !errors.Is(err, ErrInvalidReply) {
			t.Errorf("a reply with %s = %v, want ErrInvalidReply", name, err)
		}
		if err != nil && strings.Contains(err.Error(), "SECRET-CONTENT") {
			t.Errorf("the error for %s repeats the reply: %v", name, err)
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

	p, c := newProvider(t, completion("{}"))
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
	c := New(Config{Endpoint: p.server.URL + "/v1/chat/completions", Model: "m", APIKey: "k", Timeout: 100 * time.Millisecond}, p.server.Client())

	start := time.Now()
	if _, err := c.Next(context.Background(), sample); !errors.Is(err, ErrTimeout) {
		t.Errorf("a slow provider = %v, want ErrTimeout", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Errorf("giving up took %v, want about the timeout", elapsed)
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
