// draw.go draws a picture on the display while the model answers. The display has no pixels, only 45
// segments, so the model gets their map, and a drawing is which segments are lit in each frame.
//
// The answer to the person is a required parameter of the tool itself, and such a call ends the turn.
// The voice starts when the model is done, and with an ordinary tool the answer comes in a second request,
// just for one confirmation. Asking for text and the call in one message proved useless: live, the
// model called draw separately 8 times out of 8 (2026-11-06). The model decides the order of text and
// call, but a parameter cannot be left without the answer. If other tools are needed the turn goes as usual and draw comes last.
package stationtools

import (
	"context"
	"slices"
	"strings"
	"time"
	"unicode"

	"google.golang.org/genai"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/displayspec"

	adkagent "google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/tool"
	"google.golang.org/adk/v2/tool/functiontool"
)

const (
	// DrawToolName is the name of the drawing tool: by it the agent recognises the call that ends the turn.
	DrawToolName = "draw"

	// stateDrawCloses means the model's last message ends the turn with a draw call (NoteDrawAnswer).
	stateDrawCloses = "draw_closes"

	drawMaxFrames    = 24
	drawFrameMin     = 100  // ms: the eye cannot follow anything faster
	drawFrameMax     = 2000 // ms
	drawFrameDefault = 300  // ms
	drawMaxSeconds   = 300
)

// drawDescription is everything the model knows about the display.
const drawDescription = `Ответить голосом и нарисовать картинку на дисплее колонки. Этот вызов и есть твой ответ: параметр answer прочтёт голос, отдельным текстом ничего не пиши. Вызов заканчивает ход, результата инструмента ждать не надо. Если для ответа нужны другие инструменты, сначала вызови их, а draw в конце.

Картинка появляется вместе с голосом, горит всё время ответа и ещё несколько секунд, потом возвращаются часы.

Когда рисовать: если картинка украсит ответ (шутка, приветствие, поздравление, сочувствие, что-то, что легко показать образом) или человек просит нарисовать. Не рисуй на каждый ответ: сухим справкам и простым командам картинка не нужна. Про погоду не рисуй: при погоде на дисплее температура. Рисунок вслух не описывай, если об этом не просили.

Что есть на дисплее. Белые сегменты: горит или нет, оттенков и пикселей нет. В ряд четыре семисегментные цифры, номера 1..4 слева направо, между второй и третьей двоеточие, справа значок градуса. Сегменты цифры N:
   aN
fN    bN
   gN
eN    cN
   dN
Двоеточие: p3 и q3. Значок градуса: deg. Мелкие точки для искр и капель: пары p1 q1 и p2 q2 у цифр 1 и 2, пары p4 q4 и p5 q5 у цифр 3 и 4, в средней ячейке между цифрами 2 и 3 ряды h1 h2, m1 m2, l1 l2 (верх, середина, низ). Формы строй из сегментов цифр.

Как рисовать: frames — кадры, в каждом имена горящих сегментов через пробел. Один кадр стоит на месте, несколько идут по кругу. Пустая строка — пустой кадр, так можно мигать.
Примеры:
улыбка ^__^: frames ["f1 a1 b1 d2 d3 f4 a4 b4"]
огонёк бежит по краю: frames ["a1","a2","a3","a4","b4","c4","d4","d3","d2","d1","e1","f1"], frame_ms 120
волна: frames ["a1 d2 a3 d4","d1 a2 d3 a4"], frame_ms 300`

// Drawing links the agent to the turn's station display.
type Drawing struct {
	// Send delivers; the hub sets it after start. lifetime 0 means the drawing lives as long as the answer.
	Send func(ctx context.Context, show *stationv1.DisplayShow, lifetime time.Duration) error
}

type drawArgs struct {
	Answer  string   `json:"answer" jsonschema:"Весь твой ответ человеку: его прочтёт голос, правила те же, что у обычного ответа."`
	Frames  []string `json:"frames" jsonschema:"Кадры рисунка: в каждом имена горящих сегментов через пробел."`
	FrameMs int      `json:"frame_ms,omitempty" jsonschema:"Сколько миллисекунд длится кадр анимации, от 100 до 2000, по умолчанию 300."`
	Seconds int      `json:"seconds,omitempty" jsonschema:"Только если человек сам просит показывать дольше ответа (на минуту, подольше): сколько секунд держать рисунок, до 300. Без такой просьбы не действует."`
}

type drawResult struct {
	Ok bool `json:"ok"`
	// Ignored are names the display does not have. The rest is drawn: the answer does not wait over a typo.
	Ignored []string `json:"ignored,omitempty"`
	Error   string   `json:"error,omitempty"`
}

// Tool registers draw with the agent.
func (d *Drawing) Tool() (tool.Tool, error) {
	return functiontool.New(functiontool.Config{
		Name:        DrawToolName,
		Description: drawDescription,
	}, func(ctx adkagent.Context, args drawArgs) (drawResult, error) {
		if closes, _ := ctx.State().Get(stateDrawCloses); closes == true {
			ctx.Actions().SkipSummarization = true
		}
		// The person sets the duration. Live, the model set it itself 7 times out of 8 (2026-11-06), and the drawing
		// ran on a timer: it did not last to the end of a long answer and stayed lit after «новый вопрос».
		heard, _ := ctx.State().Get(StateHeard)
		if phrase, _ := heard.(string); !asksToHold(phrase) {
			args.Seconds = 0
		}
		return d.draw(ctx, args), nil
	})
}

func (d *Drawing) draw(ctx context.Context, args drawArgs) drawResult {
	if d.Send == nil {
		return drawResult{Error: "дисплей не подключён"}
	}
	frames, ignored := ParseFrames(args.Frames)
	if len(frames) == 0 {
		return drawResult{Ignored: ignored, Error: "в кадрах нет ни одного сегмента дисплея"}
	}
	show := &stationv1.DisplayShow{Frames: frames, FrameMs: frameMs(args.FrameMs)}
	lifetime := time.Duration(min(args.Seconds, drawMaxSeconds)) * time.Second
	if err := d.Send(ctx, show, max(lifetime, 0)); err != nil {
		return drawResult{Ignored: ignored, Error: err.Error()}
	}
	return drawResult{Ok: true, Ignored: ignored}
}

func frameMs(ms int) int32 {
	if ms <= 0 {
		return drawFrameDefault
	}
	return int32(min(max(ms, drawFrameMin), drawFrameMax))
}

// ParseFrames builds the drawing's frames from strings of segment names. Names the display does not have
// are dropped and returned separately. A drawing where no segment is lit is no drawing: there are no frames.
func ParseFrames(raw []string) (frames []*stationv1.DisplayFrame, ignored []string) {
	drawn := false
	for _, line := range raw[:min(len(raw), drawMaxFrames)] {
		f := &stationv1.DisplayFrame{}
		// The model mixes commas and spaces as it likes, and case too: A1 is the same segment.
		for _, name := range strings.FieldsFunc(line, func(r rune) bool { return unicode.IsSpace(r) || r == ',' }) {
			name = strings.ToLower(name)
			switch {
			case !displayspec.IsSegment(name):
				if !slices.Contains(ignored, name) {
					ignored = append(ignored, name)
				}
			case !slices.Contains(f.Segments, name):
				f.Segments = append(f.Segments, name)
				drawn = true
			}
		}
		frames = append(frames, f)
	}
	if !drawn {
		return nil, ignored
	}
	return frames, ignored
}

// NoteDrawAnswer looks at every finished model message: does it end the turn. The flag lives
// in the turn's state because the tool itself does not see the message: ADK does not give it the
// session in its context. The callback does not change the model's answer.
func NoteDrawAnswer(ctx adkagent.Context, resp *model.LLMResponse, err error) (*model.LLMResponse, error) {
	if err == nil && resp != nil && !resp.Partial && resp.Content != nil {
		if err := ctx.State().Set(stateDrawCloses, DrawAnswer(resp.Content) != ""); err != nil {
			return nil, err
		}
	}
	return nil, nil
}

// DrawAnswer is the answer to the person that this model message ends with; "" means the turn goes on.
// Next to another tool there is no answer yet: it was written before the model saw the result.
func DrawAnswer(c *genai.Content) string {
	answer := ""
	for _, p := range c.Parts {
		if p == nil || p.FunctionCall == nil {
			continue
		}
		if p.FunctionCall.Name != DrawToolName {
			return ""
		}
		if s, _ := p.FunctionCall.Args["answer"].(string); answer == "" {
			answer = strings.TrimSpace(s)
		}
	}
	return answer
}

// holdStems and holdWords are how people ask to show it longer than the answer: «на минуту», «подольше», «подержи».
// «Час» separately and as a whole word: «сейчас» and «часто» are not about duration.
var (
	holdStems = []string{"секунд", "минут", "полминут", "полчас", "подольше", "дольше", "долго", "надолго", "подерж", "держи", "оставь"}
	holdWords = []string{"сек", "мин", "час", "часа", "часов", "часик", "часок"}
)

// asksToHold reports that the person asks to show the drawing longer than the answer.
func asksToHold(phrase string) bool {
	for _, word := range strings.FieldsFunc(strings.ToLower(phrase), func(r rune) bool { return !unicode.IsLetter(r) }) {
		if slices.Contains(holdWords, word) || slices.ContainsFunc(holdStems, func(stem string) bool { return strings.HasPrefix(word, stem) }) {
			return true
		}
	}
	return false
}

// displayTools are the display tools, only if the turn's station has one (Request.Display).
type displayTools struct {
	tools []tool.Tool
}

// DisplayToolset holds the tools that need the station's display.
func DisplayToolset(display *Display, drawing *Drawing) (tool.Toolset, error) {
	text, err := display.Tool()
	if err != nil {
		return nil, err
	}
	draw, err := drawing.Tool()
	if err != nil {
		return nil, err
	}
	return displayTools{tools: []tool.Tool{text, draw}}, nil
}

func (displayTools) Name() string { return "station_display" }

func (t displayTools) Tools(ctx adkagent.ReadonlyContext) ([]tool.Tool, error) {
	has, _ := ctx.ReadonlyState().Get(StateDisplay) // no key, no display
	if b, _ := has.(bool); b {
		return t.tools, nil
	}
	return nil, nil
}
