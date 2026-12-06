package mcpserver

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/calc"
	"github.com/alice-and-cheshire/cheshire/internal/mcpserver/mcptest"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Over MCP a tool answers with the same JSON as the integration's direct Run, and a refusal in
// the answer itself (the error field) stays an answer. Each integration's mcp_test.go used to check this.
func TestToolAnswersLikeRun(t *testing.T) {
	now := func() time.Time { return time.Date(2026, 12, 5, 9, 15, 0, 0, time.UTC) }
	s, err := New("calc", Deps{Now: now})
	if err != nil {
		t.Fatal(err)
	}
	cs := mcptest.Connect(t, s)
	c := &calc.Calculator{Now: now}
	for _, args := range []calc.Args{
		{Action: "eval", Expr: "17*23"},
		{Action: "convert", Value: 3.5, From: "h", To: "min"},
		{Action: "until", At: "17:40"},
		{Action: "eval"},
	} {
		mcptest.Same(t, mcptest.Call(t, cs, calc.ToolName, args), c.Run(context.Background(), args))
	}
}

// An error from run reaches the model as a tool error with the same text.
func TestToolErrorReachesModel(t *testing.T) {
	type args struct {
		N int `json:"n"`
	}
	type result struct {
		Twice int `json:"twice"`
	}
	s := mcp.NewServer(&mcp.Implementation{Name: "t", Version: "0"}, nil)
	addTool(s, "twice", "Doubles n.", true, func(_ context.Context, a args) (result, error) {
		if a.N < 0 {
			return result{}, errors.New("n must not be negative")
		}
		return result{Twice: 2 * a.N}, nil
	})
	cs := mcptest.Connect(t, s)
	if got := mcptest.Result[result](t, mcptest.Call(t, cs, "twice", args{N: 21})); got.Twice != 42 {
		t.Fatalf("twice: %+v", got)
	}
	res := mcptest.Call(t, cs, "twice", args{N: -1})
	if !res.IsError || mcptest.Text(res) != "n must not be negative" {
		t.Fatalf("error=%v %q", res.IsError, mcptest.Text(res))
	}
}
