// speaker.go — who is speaking: the utterance's fingerprint (SpeechEnded.voiceprint) against the
// profiles (internal/people). The name goes to the turn journal, the trace and the agent
// (agent.Request.Speaker). By voice: «Алиса, запомни мой голос, меня зовут Глаша» records from
// three utterances (this one and two more on request, «скажите ещё фразу»), «кто я?», «забудь мой
// голос». From the UI: a recording on the chosen station. Old firmware sends no fingerprints:
// there is no recognition, everything else works as before.
//
// Nobody can become another person by voice: only someone recognised as an existing profile can
// add to or rewrite that profile by voice; otherwise a stranger's voice would get its memory,
// schedules and adult mode. A recognised person does not create a second profile under another
// name, a child profile is not forgotten by voice, and a new profile from a child-mode turn is a
// child's from the start. Everything else is on the People page.
package hub

import (
	"log/slog"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/hub/uiapi"
	"github.com/alice-and-cheshire/cheshire/internal/people"
	"github.com/alice-and-cheshire/cheshire/internal/telemetry"

	"context"
	"errors"
	"regexp"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

// Voice routes (Turn.route).
const (
	routeVoiceEnroll = "voice_enroll"
	routeVoiceWho    = "voice_whoami"
	routeVoiceForget = "voice_forget"
)

const (
	// enrollSamples — this many utterances in a new profile.
	enrollSamples = 3
	// enrollMaxPrompts — this many times we ask for another phrase if an utterance came without a fingerprint.
	enrollMaxPrompts = 5
	// enrollTTL — an abandoned recording is forgotten.
	enrollTTL = 2 * time.Minute
)

var (
	reEnroll = regexp.MustCompile(`(?i)(?:запомни|запиши|выучи)\s+(?:мой\s+)?голос`)
	// reRewrite — the voice anew rather than added to: «перезапиши мой голос», «запомни мой голос заново».
	reRewrite = regexp.MustCompile(`(?i)перезапиш|заново|снова|ещё раз|еще раз`)
	// The name is one or two words after «меня зовут», «я», «это»; whisper capitalises names.
	reEnrollName = regexp.MustCompile(`(?:[Мм]еня\s+зовут|[Зз]овут\s+меня|(?:^|[\s,.!?])[Яя]|[Ээ]то)\s+—?\s*([А-ЯЁA-Z][а-яёa-z-]+(?:\s+[А-ЯЁA-Z][а-яёa-z-]+)?)`)
	reWhoAmI     = regexp.MustCompile(`^(?:(?:а|ну|скажи) )*(?:кто я|кто это говорит|как меня зовут|ты меня (?:узнаешь|знаешь)|узнаешь меня)$`)
	reForget     = regexp.MustCompile(`^(?:(?:пожалуйста|ну) )*(?:забудь|удали|сотри) (?:мой голос|меня)$`)
)

var (
	// Russian: the UI shows them verbatim.
	errBadName = errors.New("нужно имя до 40 символов")
	errOffline = errors.New("станция не на связи")
)

// voices — who is speaking in the turn: recognition by fingerprint, voice recording (by voice and
// from the UI), «кто я» and «забудь мой голос», child mode (childmode.go) and the person in the
// agent request (persona.go).
type voices struct {
	log     *slog.Logger
	metrics *telemetry.Metrics
	cfg     Config     // recognition and child mode thresholds
	c       *core      // station sessions, their registry and telemetry
	say     *announcer // asking for a phrase during a recording from the UI
	people  *people.People
	enroll  enrollments // voice recordings in progress
	answers answers
}

// enrollment — a voice recording in progress on a station.
type enrollment struct {
	Name string
	// Rewrite — replace the fingerprint of the profile with this name instead of averaging into it.
	Rewrite bool
	// targetID — a recording by voice into an existing profile: further utterances are taken only
	// if they are also recognised as it. "" means a new profile or a recording from the UI.
	targetID string
	// child — the new profile is a child's from the start: the recording began in child mode.
	child bool
	// model — the fingerprint version of the recording (the first utterance); utterances of another version are not taken.
	model    string
	samples  [][]float32
	prompts  int
	Started  time.Time
	lastSeen time.Time
}

// enrollments — recordings per station.
type enrollments struct {
	mu    sync.Mutex
	byDev map[string]*enrollment
}

func (e *enrollments) get(device string) *enrollment {
	e.mu.Lock()
	defer e.mu.Unlock()
	en := e.byDev[device]
	if en != nil && time.Since(en.lastSeen) > enrollTTL {
		delete(e.byDev, device)
		return nil
	}
	return en
}

func (e *enrollments) set(device string, en *enrollment) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.byDev == nil {
		e.byDev = map[string]*enrollment{}
	}
	if en == nil {
		delete(e.byDev, device)
		return
	}
	e.byDev[device] = en
}

func (v *voices) enrollmentStatus() []uiapi.Enrollment {
	out := []uiapi.Enrollment{}
	for _, st := range v.c.reg.List() {
		en := v.enroll.get(st.DeviceID)
		if en == nil {
			continue
		}
		v.enroll.mu.Lock()
		n := len(en.samples)
		v.enroll.mu.Unlock()
		out = append(out, uiapi.Enrollment{DeviceID: st.DeviceID, Station: st.Name, Name: en.Name, Samples: n,
			Needed: enrollSamples, StartedAt: en.Started.UTC()})
	}
	return out
}

// voiceThresholds — the recognition threshold and lead.
func (v *voices) voiceThresholds() (float64, float64) {
	th, mg := v.cfg.VoiceThreshold, v.cfg.VoiceMargin
	if th <= 0 {
		th = people.DefaultThreshold
	}
	if mg <= 0 {
		mg = people.DefaultMargin
	}
	return th, mg
}

// identify — who spoke in the turn: the name and similarity for the report, the metric and the
// span; then whether it is a child (childmode.go).
func (v *voices) identify(ctx context.Context, sess *stationSession, in turnInput, rep *turnReport) {
	v.matchSpeaker(ctx, sess, in, rep)
	rep.childMode = v.childMode(rep)
	rep.childMode = sess.child.carry(rep, time.Now())
	rep.unverified = v.unverified(rep)
	v.noteChildMode(ctx, sess, rep)
	if rep.childMode != "" {
		trace.SpanFromContext(ctx).SetAttributes(attribute.String("cheshire.child_mode", rep.childMode))
	}
}

func (v *voices) matchSpeaker(ctx context.Context, sess *stationSession, in turnInput, rep *turnReport) {
	if t := in.traits; t != nil {
		v.metrics.Features().AddSpeakerTraits(ctx, sess.st.Name, t.GetChild(), t.GetFemale())
	}
	if len(in.voiceprint) == 0 {
		v.metrics.Features().AddSpeakerMatch(ctx, sess.st.Name, "no_voiceprint")
		return
	}
	rep.voiceprint = true
	th, mg := v.voiceThresholds()
	m, ok := v.people.Voices.Match(in.voiceprint, in.voiceprintModel, th, mg)
	if !ok {
		v.metrics.Features().AddSpeakerMatch(ctx, sess.st.Name, "unknown")
		return
	}
	score := m.Score
	rep.speakerScore = &score
	result := "unknown"
	if m.Known {
		rep.speaker, rep.speakerID, rep.speakerChild = m.Name, m.ID, m.Child
		result = "known"
	}
	v.metrics.Features().AddSpeakerMatch(ctx, sess.st.Name, result)
	trace.SpanFromContext(ctx).SetAttributes(attribute.String("cheshire.speaker", rep.speaker),
		attribute.Float64("cheshire.speaker.score", score))
}

// voiceRoute — recording, «кто я», «забудь мой голос»; false means the turn is not about voices.
func (v *voices) voiceRoute(ctx context.Context, sess *stationSession, rep *turnReport, in turnInput, text string, run *replyRun) bool {
	device := sess.st.DeviceID
	if en := v.enroll.get(device); en != nil {
		if in.start == startWake {
			// The person called again, so the recording is over: save what we have.
			v.finishEnrollment(ctx, sess, en, false)
		} else {
			v.continueEnrollment(ctx, sess, rep, in, en, run)
			return true
		}
	}
	switch {
	case reEnroll.MatchString(text):
		v.startEnrollment(ctx, sess, rep, in, text, run)
		return true
	case reWhoAmI.MatchString(normPhrase(text)):
		rep.route = routeVoiceWho
		switch {
		case !rep.voiceprint:
			rep.answer = v.noPrintPhrase(sess.st.DeviceID)
		case rep.speaker == "":
			rep.answer = phraseVoiceUnknown
		default:
			rep.answer = "Вы — " + rep.speaker + "."
		}
		v.answers.say(ctx, sess, rep, utterance{Text: rep.answer, Generic: phraseNotHeard})
		return true
	case reForget.MatchString(normPhrase(text)):
		rep.route = routeVoiceForget
		switch {
		case !rep.voiceprint:
			rep.answer = v.noPrintPhrase(sess.st.DeviceID)
		case rep.speakerID == "":
			rep.answer = phraseVoiceUnknown
		case rep.speakerChild:
			// Otherwise a child would take child mode off: forget the voice and record again.
			rep.answer = phraseVoiceChildForget
			v.log.InfoContext(ctx, "voice forget refused: child profile", "name", rep.speaker)
		default:
			// Voice, memory and schedule labels together: without the voice, the memory is nobody's.
			if _, err := v.forgetPerson(ctx, rep.speakerID, "voice"); err != nil {
				rep.err = err
				rep.answer = phraseAgentDown
			} else {
				rep.answer = "Забыла ваш голос и всё, что вы просили запомнить, " + rep.speaker + "."
			}
		}
		v.answers.speak(ctx, sess, rep, rep.answer)
		return true
	}
	return false
}

// enrollName — the name from «запомни мой голос, меня зовут Глаша».
func enrollName(text string) string {
	m := reEnrollName.FindStringSubmatch(text)
	if m == nil {
		return ""
	}
	return strings.TrimSpace(m[1])
}

func (v *voices) startEnrollment(ctx context.Context, sess *stationSession, rep *turnReport, in turnInput, text string, run *replyRun) {
	rep.route = routeVoiceEnroll
	name := enrollName(text)
	switch {
	case len(in.voiceprint) == 0:
		rep.answer = v.noPrintPhrase(sess.st.DeviceID)
		v.answers.speak(ctx, sess, rep, rep.answer)
		return
	case name == "":
		rep.answer = "Как вас зовут? Скажите: «Алиса, запомни мой голос, меня зовут…» — и имя."
		v.answers.speak(ctx, sess, rep, rep.answer)
		return
	}
	existing, exists := v.people.Voices.ByName(name)
	switch {
	case rep.speakerID != "" && (!exists || existing.ID != rep.speakerID):
		// A recognised voice under another name: a second profile of the same person would make both
		// unrecognisable (the lead between them is zero), and under someone else's name it would
		// become someone else.
		rep.answer = "Ваш голос я уже знаю: вы — " + rep.speaker + "."
		v.log.InfoContext(ctx, "voice enrollment refused: speaker already known", "device", sess.st.DeviceID,
			"name", name, "known_as", rep.speaker)
		v.answers.speak(ctx, sess, rep, rep.answer)
		return
	case exists && rep.speakerID != existing.ID:
		rep.answer = "Голос по имени " + existing.Name + " уже записан, а ваш я не узнала. " + phraseVoiceRewriteUI
		v.log.InfoContext(ctx, "voice enrollment refused: profile of another voice", "device", sess.st.DeviceID, "name", name)
		v.answers.speak(ctx, sess, rep, rep.answer)
		return
	}
	now := time.Now()
	en := &enrollment{Name: name, Rewrite: reRewrite.MatchString(text), targetID: rep.speakerID, child: rep.childMode != "",
		model: in.voiceprintModel, samples: [][]float32{in.voiceprint}, Started: now, lastSeen: now}
	v.enroll.set(sess.st.DeviceID, en)
	v.log.InfoContext(ctx, "voice enrollment started", "device", sess.st.DeviceID, "name", name, "rewrite", en.Rewrite, "source", "voice")
	v.askNextSample(ctx, sess, rep, run, name+", "+lowerFirst(phraseVoiceMore))
}

// StartEnrollment — a voice recording from the UI: the station asks for a phrase and listens.
// rewrite — replace the fingerprint of the profile with this name (memory and flags stay).
func (v *voices) StartEnrollment(ctx context.Context, deviceID, name string, rewrite bool) error {
	name = strings.TrimSpace(name)
	sess := v.c.snapshotSession(deviceID)
	switch {
	case name == "" || len([]rune(name)) > 40:
		return errBadName
	case sess == nil:
		return errOffline
	}
	now := time.Now()
	v.enroll.set(deviceID, &enrollment{Name: name, Rewrite: rewrite, Started: now, lastSeen: now})
	v.log.InfoContext(ctx, "voice enrollment started", "device", deviceID, "name", name, "rewrite", rewrite, "source", "ui")
	go func() {
		bg := context.WithoutCancel(ctx)
		if err := v.say.announce(bg, sess, "enroll", utterance{Text: name + ", скажите какую-нибудь фразу.", Generic: phraseVoiceMore}); err == nil {
			v.say.openListen(bg, sess)
		}
	}()
	return nil
}

// CancelEnrollment — abandons the recording on a station.
func (v *voices) CancelEnrollment(deviceID string) bool {
	if v.enroll.get(deviceID) == nil {
		return false
	}
	v.enroll.set(deviceID, nil)
	v.metrics.Features().AddEnrollment(context.Background(), "abandoned")
	return true
}

// continueEnrollment — an utterance into a recording in progress: the fingerprint into the pool, another phrase, or done.
func (v *voices) continueEnrollment(ctx context.Context, sess *stationSession, rep *turnReport, in turnInput, en *enrollment, run *replyRun) {
	rep.route = routeVoiceEnroll
	v.enroll.mu.Lock()
	en.lastSeen = time.Now()
	if len(en.samples) == 0 {
		en.model = in.voiceprintModel // a recording from the UI: the version comes from the first utterance
	}
	// An utterance goes into someone else's profile only if it is also recognised as them.
	usable := len(in.voiceprint) > 0 && in.voiceprintModel == en.model && (en.targetID == "" || rep.speakerID == en.targetID)
	if usable {
		en.samples = append(en.samples, in.voiceprint)
	} else {
		en.prompts++
	}
	n, prompts := len(en.samples), en.prompts
	v.enroll.mu.Unlock()
	if n >= enrollSamples || prompts >= enrollMaxPrompts {
		rep.answer = v.finishEnrollment(ctx, sess, en, true)
		v.answers.speak(ctx, sess, rep, rep.answer)
		return
	}
	text := phraseVoiceMore
	if !usable {
		text = phraseNotHeard + " " + phraseVoiceMore
	}
	v.askNextSample(ctx, sess, rep, run, text)
}

// askNextSample — asks for another phrase and opens a listening window after it (without the chain
// limit: the recording is limited by its own enrollMaxPrompts).
func (v *voices) askNextSample(ctx context.Context, sess *stationSession, rep *turnReport, run *replyRun, text string) {
	rep.answer = text
	rep.followup = true
	run.expect.Store(true)
	run.unlimited.Store(true)
	v.answers.say(ctx, sess, rep, utterance{Text: text, Generic: phraseVoiceMore})
}

// finishEnrollment — saves what was collected; the answer is what to tell the person.
func (v *voices) finishEnrollment(ctx context.Context, sess *stationSession, en *enrollment, speak bool) string {
	v.enroll.set(sess.st.DeviceID, nil)
	v.enroll.mu.Lock()
	samples := en.samples
	v.enroll.mu.Unlock()
	if len(samples) == 0 {
		v.metrics.Features().AddEnrollment(ctx, "abandoned")
		return phraseNotHeard
	}
	p, err := v.people.Voices.Enroll(en.Name, en.model, samples, en.Rewrite, en.child)
	if err != nil {
		v.log.WarnContext(ctx, "voice profile not saved", "device", sess.st.DeviceID, "err", err)
		v.metrics.Features().AddEnrollment(ctx, "abandoned")
		return phraseAgentDown
	}
	v.metrics.Features().AddEnrollment(ctx, "saved")
	v.metrics.Features().SetVoiceProfiles(ctx, v.people.Voices.Count())
	v.log.InfoContext(ctx, "voice profile saved", "device", sess.st.DeviceID, "name", p.Name, "samples", p.Samples,
		"added", len(samples), "child", p.Child, "model", p.Model)
	if !speak {
		return ""
	}
	return "Запомнила, " + p.Name + "."
}

func lowerFirst(s string) string {
	r := []rune(s)
	if len(r) == 0 {
		return s
	}
	return strings.ToLower(string(r[0])) + string(r[1:])
}

// noPrintPhrase — why the turn has no fingerprint. A station with a working model simply did not
// get enough voice in this phrase; «колонка не различает голоса» is only for firmware without the
// model (a Mini answered «Алиса, кто я?» that way with a live model, 2026-11-29).
func (v *voices) noPrintPhrase(deviceID string) string {
	for _, m := range v.c.telemetryOf(deviceID).GetModels() {
		if m.GetName() == "voiceprint" && m.GetState() == stationv1.ModelState_MODEL_STATE_ACTIVE {
			return phraseVoiceShort
		}
	}
	return phraseVoiceNoPrint
}
