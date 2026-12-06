package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	adkagent "google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/tool"
	"google.golang.org/adk/v2/tool/functiontool"
)

const tavilyURL = "https://api.tavily.com/search"

// Tavily is the web_search tool. "fast" depth answers in ~1.3 s against ~2.2 s
// for "basic", which matters when the whole turn has a few seconds.
type Tavily struct {
	Key   string
	Depth string
	URL   string
	HTTP  *http.Client
}

type searchArgs struct {
	Query     string `json:"query" jsonschema:"Поисковый запрос. Для погоды, событий и цен укажи место и дату словами."`
	Topic     string `json:"topic,omitempty" jsonschema:"general (по умолчанию) или news для свежих новостей"`
	TimeRange string `json:"time_range,omitempty" jsonschema:"day, week, month или year: насколько свежими должны быть страницы; для новостей «сегодня» — day"`
}

var timeRanges = map[string]bool{"day": true, "week": true, "month": true, "year": true}

type searchHit struct {
	Title   string `json:"title"`
	Content string `json:"content"`
	URL     string `json:"url"`
}

type searchResult struct {
	Answer  string      `json:"answer,omitempty"`
	Results []searchHit `json:"results"`
}

// Excerpts are cut so five of them stay a small part of the model's context.
const maxExcerpt = 600

// Tool wraps Search as an ADK function tool.
func (t *Tavily) Tool() (tool.Tool, error) {
	return functiontool.New(functiontool.Config{
		Name: "web_search",
		Description: "Поиск в интернете: погода, новости, курсы валют, расписания, цены и любые факты, " +
			"которые могли измениться. Возвращает короткий ответ поисковика и выдержки со страниц.",
	}, func(ctx adkagent.Context, args searchArgs) (searchResult, error) {
		return t.Search(ctx, args)
	})
}

// Search runs one Tavily query.
func (t *Tavily) Search(ctx context.Context, args searchArgs) (searchResult, error) {
	if strings.TrimSpace(args.Query) == "" {
		return searchResult{}, fmt.Errorf("empty query")
	}
	req := map[string]any{
		"query":          args.Query,
		"topic":          "general",
		"search_depth":   t.Depth,
		"max_results":    5,
		"include_answer": true,
	}
	if args.Topic == "news" {
		// Without a date filter "news" returns whatever ranks, often months old.
		req["topic"], req["time_range"] = "news", "week"
	}
	if timeRanges[args.TimeRange] {
		req["time_range"] = args.TimeRange
	}
	body, _ := json.Marshal(req)
	url := t.URL
	if url == "" {
		url = tavilyURL
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return searchResult{}, err
	}
	httpReq.Header.Set("Authorization", "Bearer "+t.Key)
	httpReq.Header.Set("Content-Type", "application/json")

	resp, err := t.HTTP.Do(httpReq)
	if err != nil {
		return searchResult{}, fmt.Errorf("tavily: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return searchResult{}, fmt.Errorf("tavily: HTTP %d: %s", resp.StatusCode, bytes.TrimSpace(raw[:min(len(raw), 200)]))
	}

	var out searchResult
	if err := json.Unmarshal(raw, &out); err != nil {
		return searchResult{}, fmt.Errorf("tavily: %w", err)
	}
	for i := range out.Results {
		out.Results[i].Content = truncateRunes(out.Results[i].Content, maxExcerpt)
	}
	return out, nil
}
