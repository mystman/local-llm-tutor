package llm

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

func TestParseThink(t *testing.T) {
	for _, s := range []string{"default", "on", "off"} {
		got, err := ParseThink(s)
		if err != nil || string(got) != s {
			t.Errorf("ParseThink(%q) = %q, %v; want %q, nil", s, got, err, s)
		}
	}
	for _, s := range []string{"", "true", "OFF", "high"} {
		if _, err := ParseThink(s); err == nil {
			t.Errorf("ParseThink(%q): no error", s)
		}
	}
}

// TestAnswerSendsThink checks the think field of the chat request: left out
// by default, true or false otherwise.
func TestAnswerSendsThink(t *testing.T) {
	cases := []struct {
		think Think
		want  string // the raw JSON value, "" when the field must be absent
	}{
		{ThinkDefault, ""},
		{ThinkOn, "true"},
		{ThinkOff, "false"},
	}
	for _, c := range cases {
		t.Run(string(c.think), func(t *testing.T) {
			var body map[string]json.RawMessage
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				b, _ := io.ReadAll(r.Body)
				if err := json.Unmarshal(b, &body); err != nil {
					t.Errorf("request body: %v", err)
				}
				_, _ = w.Write([]byte(`{"model":"qwen3:8b","message":{"role":"assistant","content":"ok"},"done":true}`))
			}))
			defer srv.Close()
			base, _ := url.Parse(srv.URL)

			o := newOllama(base, http.DefaultClient, "qwen3:8b", newRecorder().ins)
			o.think = c.think
			if _, err := o.Answer(context.Background(), "hi", nil); err != nil {
				t.Fatal(err)
			}
			got, ok := body["think"]
			switch {
			case c.want == "" && ok:
				t.Errorf("think = %s; want it left out", got)
			case c.want != "" && string(got) != c.want:
				t.Errorf("think = %q; want %s", got, c.want)
			}
		})
	}
}
