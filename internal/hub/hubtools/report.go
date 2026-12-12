package hubtools

// report.go — a complaint to the developers: «Алиса, запиши жалобу: ты не включила лампу в ванной»,
// «пожалуйся разработчикам, что …», «это работает плохо, сообщи об ошибке». The hub turns it into
// a GitHub issue of the project in the background (internal/hub/reporting): it gathers the last
// turns of this station, strips personal data and lets the model write the issue. The turn does not
// wait for any of that; the tool only accepts the words.

import (
	"context"
	"errors"
	"strings"

	adkagent "google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/tool"
	"google.golang.org/adk/v2/tool/functiontool"
)

// ReportTool — the name of the complaint tool.
const ReportTool = "report_problem"

// ErrReportsOff — nobody set a GitHub token: complaints go nowhere. The model reads the text.
var ErrReportsOff = errors.New("отправка жалоб не настроена")

type reportArgs struct {
	// The complaint in the person's own words, without «Алиса, запиши жалобу».
	Complaint string `json:"complaint"`
}

type reportResult struct {
	Ok    bool   `json:"ok"`
	Say   string `json:"say,omitempty"`
	Error string `json:"error,omitempty"`
}

func reportTool(h Reports) (tool.Tool, error) {
	return functiontool.New(functiontool.Config{
		Name: ReportTool,
		Description: "Жалоба разработчикам Чешира: человек недоволен тем, как ты работаешь, и просит это записать или " +
			"сообщить: «запиши жалобу: ты не включила лампу в ванной», «пожалуйся разработчикам, что ты меня не " +
			"слышишь», «это работает плохо, сообщи об ошибке». complaint — суть жалобы словами человека, без обращения " +
			"и без «запиши жалобу». Хаб сам приложит последние разговоры с этой колонкой и уберёт личное. Не " +
			"вызывай для просьб что-то сделать и для жалоб не на тебя. После вызова скажи коротко то, что в say " +
			"(«Записала, отправлю разработчикам.»), или почему не вышло (error), и не обещай сроков.",
	}, func(ctx adkagent.Context, args reportArgs) (reportResult, error) {
		return runReport(ctx, h, args), nil
	})
}

func runReport(ctx context.Context, h Reports, args reportArgs) reportResult {
	if h == nil {
		return reportResult{Error: errNoHub.Error()}
	}
	text := strings.TrimSpace(args.Complaint)
	if text == "" {
		return reportResult{Error: "нужен complaint: на что жалуется человек"}
	}
	switch err := h.Report(ctx, text); {
	case errors.Is(err, ErrReportsOff):
		return reportResult{Error: "Отправка жалоб не настроена."}
	case err != nil:
		return reportResult{Error: err.Error()}
	}
	return reportResult{Ok: true, Say: "Записала, отправлю разработчикам."}
}
