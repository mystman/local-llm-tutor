package main

import (
	"strings"
	"testing"

	"github.com/mystman/local-llm-tutor/internal/eval"
)

func TestSelectQuestions(t *testing.T) {
	all := []eval.Question{
		{ID: "q1", Kind: eval.Answerable},
		{ID: "q2", Kind: eval.NearMiss},
		{ID: "q3", Kind: eval.OffTopic},
		{ID: "q4", Kind: eval.Answerable, Trap: "t"},
	}
	ids := func(qs []eval.Question) string {
		var s []string
		for _, q := range qs {
			s = append(s, q.ID)
		}
		return strings.Join(s, ",")
	}
	tests := []struct {
		name, only, mode, want, wantErr string
	}{
		{"no filter", "", modeAnswer, "q1,q2,q3,q4", ""},
		{"first ones only", "q1,q2", modeAnswer, "q1,q2", ""}, // the rest must not slip through
		{"spaces", " q2 , q3 ", modeAnswer, "q2,q3", ""},
		{"baseline skips injection", "", modeBaseline, "q1,q2,q3", ""},
		{"unknown id", "q1,q9", modeAnswer, "", "q9"},
		{"injection id in baseline", "q4", modeBaseline, "", "q4"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := selectQuestions(all, tt.only, tt.mode)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want it to name %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if ids(got) != tt.want {
				t.Errorf("got %s, want %s", ids(got), tt.want)
			}
		})
	}
}
