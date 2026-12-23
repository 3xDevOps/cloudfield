package main

import (
	"cmp"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/cli"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/shellquote"
)

func init() {
	register(command{
		name:  "answer",
		short: "answer a session's question or permission request (cloudfield sessions <session-id> lists them)",
		usage: "cloudfield answer <session-id> <request-id> <option-id> [--values <json>] [--always]  (--always requires a running Enhanced session)\n" +
			"cloudfield answer <session-id> <question-id> [--version <n>] --option <option-id> | <answer> | -",
		example: "cloudfield answer run-d6ay38tj8j req-7 allow-1\n" +
			"cloudfield answer run-d6ay38tj8j q-1 --option wait\n" +
			"cloudfield answer run-d6ay38tj8j q-1 --version 2 --option wait\n" +
			"cloudfield answer run-d6ay38tj8j q-1 \"use the staging database\"",
		run: runAnswer,
	})
}

const answerUsage = "usage: cloudfield answer <session-id> <request-id> <option-id> [--values '<json object>'] [--always]  (--always requires a running Enhanced session)\n" +
	"   or: cloudfield answer <session-id> <question-id> [--version <n>] --option <option-id> | \"<answer>\" | -   (a session's question)\n" +
	"   or: cloudfield answer <session-id> <question-id> \"<answer>\"|-   (a teammate's question)\n" +
	"A session's question: --option chooses an option; anything else is your answer in words, - reads it from stdin.\n" +
	"On a question at version 1 with no pictures and no group, an answer that is an option's id chooses that option, as before;\n" +
	"send such words with printf '%s\\n' <words> | cloudfield answer <session-id> <question-id> -. Any other question needs --version <n>,\n" +
	"the version you reviewed, which cloudfield sessions <session-id> prints in each command that answers it.\n" +
	"Before the answer, --option and --version are flags; an answer that starts with them goes after -- or through stdin."

// answerFlags are the flags an answer's third argument may start with; any
// other argument there, even one starting with -, is the answer.
var answerFlags = []string{"option", "version"}

// versionFlag is --version: a whole decimal number from 1, given once or
// always as the same number.
type versionFlag struct{ n *int }

func (v versionFlag) String() string {
	if v.n == nil {
		return "0"
	}
	return strconv.Itoa(*v.n)
}

func (v versionFlag) Set(s string) error {
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 || strings.Trim(s, "0123456789") != "" {
		return fmt.Errorf("%q is not a question version, a whole number from 1", s)
	}
	if *v.n != 0 && *v.n != n {
		return fmt.Errorf("given twice, as %d and %d", *v.n, n)
	}
	*v.n = n
	return nil
}

// optionFlag is --option, given once or always as the same option.
type optionFlag struct{ id *string }

func (o optionFlag) String() string {
	if o.id == nil {
		return ""
	}
	return *o.id
}

func (o optionFlag) Set(s string) error {
	if *o.id != "" && *o.id != s {
		return fmt.Errorf("given twice, as %s and %s", printable(*o.id), printable(s))
	}
	*o.id = s
	return nil
}

// answerArgs is what cloudfield answer was asked: an answer, or an
// option of a session's question, at version.
type answerArgs struct {
	run, id, reply, option, values string
	version                        int
	always                         bool
}

func parseAnswerArgs(args []string) (answerArgs, error) {
	if len(args) < 3 || strings.HasPrefix(args[0], "-") || strings.HasPrefix(args[1], "-") {
		return answerArgs{}, errors.New(named(answerUsage))
	}
	a := answerArgs{run: args[0], id: args[1]}
	fs := newFlagSet("answer")
	fs.StringVar(&a.values, "values", "", "form values for an agent's question that has a form, as a JSON object")
	fs.BoolVar(&a.always, "always", false, "with allow once in a running Enhanced session, also approve later eligible tool requests in this session and its subsessions until cloudfield session set <session-id> --permission-prompts ask")
	fs.Var(optionFlag{&a.option}, "option", "the id of the option to choose for a session's question")
	fs.Var(versionFlag{&a.version}, "version", "the version of a session's question you reviewed")
	rest := args[2:]
	for len(rest) > 0 {
		name, value, inline := strings.Cut(strings.TrimPrefix(rest[0], "--"), "=")
		if !strings.HasPrefix(rest[0], "--") || !slices.Contains(answerFlags, name) {
			break
		}
		if !inline {
			if len(rest) < 2 {
				return answerArgs{}, fmt.Errorf("--%s needs a value", name)
			}
			value, rest = rest[1], rest[1:]
		}
		if err := fs.Set(name, value); err != nil {
			return answerArgs{}, fmt.Errorf("--%s: %w", name, err)
		}
		rest = rest[1:]
	}
	switch {
	case len(rest) > 1 && rest[0] == "--":
		a.reply, rest = rest[1], rest[2:]
		if len(rest) > 0 {
			return answerArgs{}, fmt.Errorf("%s\n   (after -- comes only the answer; quote it as one argument)", named(answerUsage))
		}
	case a.option == "" && len(rest) > 0:
		a.reply, rest = rest[0], rest[1:]
	}
	if err := fs.Parse(rest); err != nil {
		return answerArgs{}, err
	}
	switch {
	case fs.NArg() > 0:
		return answerArgs{}, fmt.Errorf("%s\n   (quote a text answer as one argument)", named(answerUsage))
	case a.option != "" && (a.reply != "" || a.values != "" || a.always):
		return answerArgs{}, errors.New("--option chooses an option of a session's question and takes no answer in words, --values or --always")
	case a.version != 0 && (a.values != "" || a.always):
		return answerArgs{}, errors.New("--version names the version of a session's question and takes no --values or --always")
	case a.option == "" && a.reply == "":
		return answerArgs{}, errors.New(named(answerUsage))
	}
	return a, nil
}

func runAnswer(args []string) error {
	a, err := parseAnswerArgs(args)
	if err != nil {
		return err
	}
	if a.option != "" {
		return withControl(func(c *protocol.Client) error {
			return chooseOption(c, os.Stdout, a.run, a.id, a.option, a.version)
		})
	}
	var form map[string]any
	if a.values != "" {
		if err = json.Unmarshal([]byte(a.values), &form); err != nil {
			return fmt.Errorf("--values must be a JSON object: %w", err)
		}
	}
	return withControl(func(c *protocol.Client) error {
		return answer(c, os.Stdout, stdin, a.run, a.id, a.reply, a.version, form, a.always)
	})
}

func answerID(it protocol.AttentionItem) string {
	switch {
	case it.Request != nil:
		return it.Request.ID
	case it.Message != nil:
		return it.Message.ID
	case it.Question != nil:
		return it.Question.ID
	}
	return ""
}

// An always option would change the agent's policy for later requests
// nobody confirmed.
func answerOptions(it protocol.AttentionItem) []protocol.AttentionOption {
	if it.Request == nil {
		return nil
	}
	if it.Kind != protocol.AttentionKindPermission {
		return it.Request.Options
	}
	var once []protocol.AttentionOption
	for _, o := range it.Request.Options {
		if o.Kind == "allow_once" || o.Kind == "reject_once" {
			once = append(once, o)
		}
	}
	return once
}

func runningEnhanced(r protocol.Run) bool {
	return r.ACP && r.Mode == string(domain.LaunchACP) && domain.RunStatus(r.Status).Live()
}

func uniqueAllow(options []protocol.AttentionOption, id string) bool {
	if strings.TrimSpace(id) == "" {
		return false
	}
	n := 0
	for _, option := range options {
		if option.Kind == "allow_once" || option.ID == id {
			n++
		}
	}
	return n == 1
}

// needLines is the CLI's form of the MCP connector's answer_with for it,
// an item of r. A request's time is printed only when r has
// needs_you_since: a server that sends none gives a request the session's
// last status change.
func needLines(it protocol.AttentionItem, r protocol.Run) []string {
	run, id := it.RunID, answerID(it)
	text := it.Reason
	switch {
	case it.Request != nil:
		text = cmp.Or(it.Request.Title, it.Reason)
	case it.Message != nil:
		text = it.Message.Body
	case it.Question != nil:
		text = it.Question.Text
	}
	head := run + " " + it.Kind
	if id != "" {
		head += " " + id
	}
	if it.Question != nil && it.Question.Version > 1 {
		head += fmt.Sprintf(" version %d", it.Question.Version)
	}
	lines := []string{head + ": " + printable(text)}
	add := func(format string, a ...any) { lines = append(lines, "  "+fmt.Sprintf(format, a...)) }
	if it.Since != "" && (it.Request == nil || r.NeedsYouSince != nil) {
		add("since %s", printable(it.Since))
	}
	quoted := shellquote.Quote(id)
	switch it.Kind {
	case protocol.AttentionKindPermission, protocol.AttentionKindQuestion:
		options := answerOptions(it)
		switch {
		case it.Request == nil || len(it.Request.Options) == 0:
			add(named("answer it in the session's terminal: cloudfield attach %s"), run)
		case len(options) == 0:
			add("it offers no allow once or reject once option, and %s answer never answers for always; decide it in the Cloudfield dashboard", cli.SelfCommand())
		default:
			if it.Request.URL != "" {
				add("open %s, then:", printable(it.Request.URL))
			}
			for _, o := range options {
				// A command is offered only for an id it carries unchanged.
				if printable(o.ID) != o.ID {
					add("the option %s has an id with control characters; decide it in the Cloudfield dashboard", printable(o.Label))
					continue
				}
				add(named("cloudfield answer %s %s %s    # %s"), run, quoted, shellquote.Quote(printable(o.ID)), printable(o.Label))
				// Only a server with Always allow says what kind of tool a request is for.
				if o.Kind == "allow_once" && it.Kind == protocol.AttentionKindPermission && runningEnhanced(r) && domain.AutoAllowToolKind(it.Request.ToolKind) && uniqueAllow(it.Request.Options, o.ID) {
					// Line breaks and control characters print as spaces above.
					if printable(text) != text {
						add("the request has line breaks or control characters shown here as spaces; read it in the Cloudfield dashboard before allowing with --always")
						continue
					}
					add(named("cloudfield answer %s %s %s --always    # %s, and every later request to use a tool in this session and every subsession under it"), run, quoted, shellquote.Quote(printable(o.ID)), printable(o.Label))
				}
			}
			if len(it.Request.Schema) > 0 {
				add("an option that accepts takes --values '<json object>' for the form %s", printable(string(it.Request.Schema)))
			}
		}
	case protocol.AttentionKindRoomQuestion:
		if it.Message == nil {
			add("open the session in the Cloudfield dashboard")
			break
		}
		add(named("cloudfield answer %s %s \"<answer>\""), run, quoted)
	case protocol.AttentionKindAsk:
		askLines(it, add)
	case protocol.AttentionKindConversation:
		for _, line := range conversationCommands(r) {
			add("%s", line)
		}
	case protocol.AttentionKindNeedsInput, protocol.AttentionKindBlocked:
		if it.Stalled == string(domain.StallMessageBehindTurn) {
			// A message would wait behind the same turn.
			add(named("cloudfield interrupt %s"), run)
			break
		}
		if strings.HasPrefix(it.Reason, domain.ProviderRefusedReasonPrefix) {
			// A reply gets one more refusal. The other two need the
			// session's agent, which has no sandbox to run in.
			if r.Sandbox != nil && r.Sandbox.State == protocol.SandboxNone {
				add(named("cloudfield resume %s    # starts a new sandbox"), run)
				break
			}
			add(named("cloudfield session conversation %s new    # starts another in its place"), run)
			add(named("cloudfield session set %s --model <model>"), run)
			break
		}
		add(named("cloudfield message %s \"<reply>\""), run)
	case protocol.AttentionKindReady:
		add(named("cloudfield publish %s"), run)
		add(named("cloudfield close %s --outcome merged"), run)
	case protocol.AttentionKindFailed:
		add(named("cloudfield logs %s"), run)
		add(named("cloudfield message %s \"<reply>\""), run)
		add(named("cloudfield close %s --outcome abandoned"), run)
	default:
		add("open the session in the Cloudfield dashboard")
	}
	return lines
}

// askLines says how a session's question to its owner is answered: by an
// option's id or in words, what the session picks and takes at its
// deadline, and where the answer goes once the session ended.
func askLines(it protocol.AttentionItem, add func(string, ...any)) {
	q, run := it.Question, it.RunID
	if q == nil {
		add("open the session in the Cloudfield dashboard")
		return
	}
	quoted := shellquote.Quote(q.ID)
	label := func(id string) string {
		for _, o := range q.Options {
			if o.ID == id {
				return printable(o.Label)
			}
		}
		return printable(id)
	}
	if q.Pick != "" {
		add("the session picks %s (%s): %s", printable(q.Pick), label(q.Pick), printable(q.Reason))
	}
	if q.Default != "" {
		add("default %s (%s), taken at %s if nobody answers", printable(q.Default), label(q.Default), printable(q.Deadline))
	}
	answers := !q.Ended || q.ToParent
	switch {
	case !answers:
		add("the session ended and nothing reads an answer now; dismiss it in the Cloudfield dashboard")
	case q.Ended:
		add("the session ended; an answer goes to its parent session")
	}
	// A question past its first version, with pictures or in a group is
	// answered only at the version reviewed, so its commands name it.
	pinned := ""
	if !wordsChooseOption(q) {
		pinned = fmt.Sprintf(" --version %d", q.Version)
	}
	// The server takes only letters, digits, - and _ in an option's id.
	pictures := 0
	for _, o := range q.Options {
		if answers {
			add(named("cloudfield answer %s %s%s --option %s    # %s"), run, quoted, pinned, o.ID, printable(o.Label))
		} else {
			add("option %s: %s", o.ID, printable(o.Label))
		}
		for i, p := range o.Pictures {
			expired := ""
			if p.Expired {
				expired = " (expired)"
			}
			add("  picture %d, %s: %s%s", i+1, printable(p.Viewport), printable(p.Caption), expired)
		}
		pictures += len(o.Pictures)
	}
	if answers {
		add(named("cloudfield answer %s %s%s \"<answer>\""), run, quoted, pinned)
	}
	switch pictures {
	case 0:
	case 1:
		add(named("this question has 1 picture, which a terminal cannot show; view it in Needs you in the Cloudfield dashboard (cloudfield gui)"))
	default:
		add(named("this question has %d pictures, which a terminal cannot show; view them in Needs you in the Cloudfield dashboard (cloudfield gui)"), pictures)
	}
}

func printNeeds(w io.Writer, r protocol.Run, items []protocol.AttentionItem) error {
	for _, it := range items {
		if it.RunID != r.ID {
			continue
		}
		if _, err := fmt.Fprintln(w, strings.Join(needLines(it, r), "\n")); err != nil {
			return err
		}
	}
	return nil
}

// answerAsk answers a session's question to its owner with option, or with
// reply in words, - reading them from stdin, at version, the version the
// person reviewed. A question wordsChooseOption calls plain needs no
// version, and there a reply that is an option's id chooses it; any other
// needs version, and refuses such a reply.
func answerAsk(c *protocol.Client, w io.Writer, stdin io.Reader, r protocol.Run, it protocol.AttentionItem, option, reply string, version int) error {
	q := it.Question
	plain := wordsChooseOption(q)
	quoted := shellquote.Quote(q.ID)
	if version == 0 && !plain {
		return fmt.Errorf(named("question %s on session %s has pictures, a group or a later version, so name the version you reviewed with --version <n>; it is now:\n%s"),
			q.ID, it.RunID, strings.Join(needLines(it, r), "\n"))
	}
	target := it.RunID + " " + quoted
	if version != 0 {
		target += fmt.Sprintf(" --version %d", version)
	}
	params := protocol.QuestionAnswerParams{QuestionID: q.ID, Version: version, IdempotencyKey: answerKey()}
	label := func(id string) (string, bool) {
		for _, o := range q.Options {
			if o.ID == id {
				return printable(o.Label), true
			}
		}
		return "", false
	}
	shown := "in words"
	if option != "" {
		l, ok := label(option)
		if !ok {
			ids := make([]string, 0, len(q.Options))
			for _, o := range q.Options {
				ids = append(ids, o.ID)
			}
			return fmt.Errorf(named("question %s on session %s has no option %s: choose one of %s, or answer in words: cloudfield answer %s \"<answer>\""),
				q.ID, it.RunID, printable(option), strings.Join(ids, ", "), target)
		}
		params.OptionID, shown = option, fmt.Sprintf("%s (%s)", option, l)
	} else if l, ok := label(reply); ok && plain {
		params.OptionID, shown = reply, fmt.Sprintf("%s (%s)", reply, l)
	} else {
		if ok {
			return fmt.Errorf(named("%s is the id of option %s (%s); to choose it: cloudfield answer %s --option %s. To send %s as words: printf '%%s\\n' %s | cloudfield answer %s -"),
				reply, reply, l, target, reply, shellquote.Quote(reply), shellquote.Quote(reply), target)
		}
		text, err := stdinText(reply, "answer", stdin)
		if err != nil {
			return err
		}
		params.Text = text
	}
	var res protocol.QuestionAnswerResult
	if err := c.Call(protocol.MethodQuestionAnswer, params, &res); err != nil {
		return questionRefused(it.RunID, controlHeld(it.RunID, err), func() string {
			if now, perr := pending(c, r, q.ID); perr == nil && now.Question != nil {
				return strings.Join(needLines(*now, r), "\n")
			}
			return ""
		})
	}
	_, err := fmt.Fprintf(w, "session %s question %s: %s %s\n", it.RunID, q.ID, strings.ReplaceAll(res.State, "_", " "), shown)
	return err
}

// wordsChooseOption reports whether a reply equal to an option's id
// chooses that option, as it did before questions had versions: only for
// a question at version 1 with no pictures and no group.
func wordsChooseOption(q *protocol.AttentionQuestion) bool {
	if q.Version > 1 || q.Group != nil {
		return false
	}
	for _, o := range q.Options {
		if len(o.Pictures) > 0 {
			return false
		}
	}
	return true
}

// answerKey is a new idempotency key for one answer.
func answerKey() string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	return "cli-answer-" + hex.EncodeToString(b[:])
}

// questionRefused adds where to look next to the server's version_changed,
// already_answered and pictures_expired refusals; any other error passes
// through. now lists the question as it is now, "" when it cannot be
// read: one that took its default is not in cloudfield sessions.
func questionRefused(runID string, err error, now func() string) error {
	var perr *protocol.Error
	if !errors.As(err, &perr) || perr.Code != protocol.CodeConflict {
		return err
	}
	var data protocol.QuestionRefusal
	if json.Unmarshal(perr.Data, &data) != nil {
		return err
	}
	switch data.Reason {
	case protocol.ErrorReasonVersionChanged:
		if listed := now(); listed != "" {
			return fmt.Errorf("%s; it is now:\n%s", perr.Message, listed)
		}
		return fmt.Errorf(named("%s; cloudfield sessions %s lists it as it is now"), perr.Message, runID)
	case protocol.ErrorReasonAlreadyAnswered:
		return fmt.Errorf(named("%s; Past questions in Needs you in the Cloudfield dashboard (cloudfield gui) shows the answer"), perr.Message)
	case protocol.ErrorReasonPicturesExpired:
		return fmt.Errorf(named("%s; Ask for new pictures is in Needs you in the Cloudfield dashboard (cloudfield gui)"), perr.Message)
	}
	return err
}

func controlHeld(runID string, err error) error {
	var perr *protocol.Error
	if !errors.As(err, &perr) || perr.Code != protocol.CodeConflict {
		return err
	}
	var data struct {
		Reason string `json:"reason"`
	}
	if json.Unmarshal(perr.Data, &data) != nil || data.Reason != protocol.ErrorReasonControlHeld {
		return err
	}
	return fmt.Errorf(named("%s; ask the member in control to answer, or send your answer to the agent with cloudfield message %s -"), perr.Message, runID)
}

// pending is what session r has pending for the caller with id. A
// question that took its default in a live session still takes a late
// answer, however long ago, so defaults are read from the session's start;
// they are not pending, so they are looked up last.
func pending(c *protocol.Client, r protocol.Run, id string) (*protocol.AttentionItem, error) {
	var listed protocol.AttentionListResult
	if err := c.Call(protocol.MethodAttentionList, protocol.AttentionListParams{WorkspaceID: r.WorkspaceID, DefaultedSince: r.CreatedAt}, &listed); err != nil {
		return nil, err
	}
	items := slices.Concat(listed.Items, slices.DeleteFunc(listed.Defaulted, func(it protocol.AttentionItem) bool { return it.Question.Ended }))
	for i := range items {
		if items[i].RunID == r.ID && answerID(items[i]) == id {
			return &items[i], nil
		}
	}
	if slices.ContainsFunc(r.PendingInputs, func(in domain.RunInputRequest) bool { return in.ID == id }) {
		return nil, fmt.Errorf(named("request %s on session %s is queued behind the one the server is showing; answer that one first, then cloudfield sessions %s shows the next"), id, r.ID, r.ID)
	}
	return nil, fmt.Errorf(named("session %s has nothing pending for you with id %s; it may be answered already. cloudfield sessions %s lists what is pending"), r.ID, id, r.ID)
}

// chooseOption answers a session's question to its owner with option, at
// version, the version the person reviewed.
func chooseOption(c *protocol.Client, w io.Writer, runID, id, option string, version int) error {
	r, err := getRun(c, runID)
	if err != nil {
		return err
	}
	it, err := pending(c, r, id)
	if err != nil {
		return err
	}
	switch {
	case it.Kind == protocol.AttentionKindRoomQuestion:
		return fmt.Errorf(named("%s is a teammate's question, answered in words: cloudfield answer %s %s \"<answer>\""), id, r.ID, shellquote.Quote(id))
	case it.Kind != protocol.AttentionKindAsk || it.Question == nil:
		return fmt.Errorf(named("--option chooses an option of a session's question; %s is a %s: cloudfield answer %s %s <option-id>"), id, it.Kind, r.ID, shellquote.Quote(id))
	}
	return answerAsk(c, w, nil, r, *it, option, "", version)
}

func answer(c *protocol.Client, w io.Writer, stdin io.Reader, runID, id, reply string, version int, values map[string]any, always bool) error {
	r, err := getRun(c, runID)
	if err != nil {
		return err
	}
	if version != 0 && strings.HasPrefix(id, domain.SudoRequestPrefix) {
		return fmt.Errorf("--version names the version of a session's question; %s is a sudo request", id)
	}
	if always && strings.HasPrefix(id, domain.SudoRequestPrefix) {
		return fmt.Errorf("--always is for an agent's permission request; %s is a sudo request, which is asked every time", id)
	}
	// attention.list shows a sudo request only to those who may allow it,
	// while anyone who can steer may deny it; the server says which.
	if strings.HasPrefix(id, domain.SudoRequestPrefix) {
		if values != nil {
			return fmt.Errorf("--values is for an agent's question; %s is a sudo request", id)
		}
		if err = c.Call(protocol.MethodRunInputRespond, protocol.RunInputRespondParams{RunID: r.ID, RequestID: id, OptionID: reply}, nil); err != nil {
			return err
		}
		_, err = fmt.Fprintf(w, "session %s sudo request %s: answered %s\n", r.ID, id, reply)
		return err
	}
	it, err := pending(c, r, id)
	if err != nil {
		return err
	}
	if version != 0 && it.Kind != protocol.AttentionKindAsk {
		return fmt.Errorf("--version names the version of a session's question; %s is a %s", id, it.Kind)
	}
	if values != nil && it.Kind != protocol.AttentionKindQuestion {
		return fmt.Errorf("--values is for an agent's question; %s is a %s", id, it.Kind)
	}
	if always && it.Kind != protocol.AttentionKindPermission {
		return fmt.Errorf("--always is for an agent's permission request; %s is a %s", id, it.Kind)
	}
	key := "cli-answer-" + id
	switch it.Kind {
	case protocol.AttentionKindAsk:
		return answerAsk(c, w, stdin, r, *it, "", reply, version)
	case protocol.AttentionKindRoomQuestion:
		if it.Message == nil {
			break
		}
		text, readErr := stdinText(reply, "answer", stdin)
		if readErr != nil {
			return readErr
		}
		var res protocol.RunRoomPostResult
		if err = c.Call(protocol.MethodRunRoomPost, protocol.RunRoomPostParams{WorkspaceID: it.WorkspaceID, RunID: r.ID,
			Kind: protocol.RoomMessageReply, Body: text, CorrelationID: id, IdempotencyKey: key}, &res); err != nil {
			return err
		}
		_, err = fmt.Fprintf(w, "replied to question %s on session %s\n", id, r.ID)
		return err
	case protocol.AttentionKindQuestion, protocol.AttentionKindPermission:
		if it.Request == nil || len(it.Request.Options) == 0 {
			return fmt.Errorf(named("session %s's %s is answered in its terminal: cloudfield attach %s"), r.ID, it.Kind, r.ID)
		}
		var picked *protocol.AttentionOption
		options := answerOptions(*it)
		for i := range options {
			if options[i].ID == reply {
				picked = &options[i]
			}
		}
		if picked == nil {
			ids := make([]string, 0, len(options))
			for _, o := range options {
				ids = append(ids, o.ID)
			}
			instead := "decide it in the Cloudfield dashboard"
			if len(ids) > 0 {
				instead = "pick one of " + strings.Join(ids, ", ") + ", or " + instead
			}
			for _, o := range it.Request.Options {
				if o.ID == reply {
					return fmt.Errorf(named("option %s is not allow once or reject once, and cloudfield answer never answers for always: %s"), reply, instead)
				}
			}
			return fmt.Errorf("session %s's %s %s has no option %s: %s", r.ID, it.Kind, id, reply, instead)
		}
		// The answer is an option's id: one that two options share could be taken for the other.
		if n := len(slices.DeleteFunc(slices.Clone(it.Request.Options), func(o protocol.AttentionOption) bool { return o.ID != picked.ID })); n != 1 {
			return fmt.Errorf("session %s's %s %s has %d options with the id %s, so no answer can tell them apart; interrupt the turn and have the agent ask again", r.ID, it.Kind, id, n, printable(picked.ID))
		}
		params := protocol.RunInputRespondParams{RunID: r.ID, RequestID: id, OptionID: picked.ID, Values: values}
		if always {
			if picked.Kind != "allow_once" {
				return fmt.Errorf("--always goes with the allow once option; %s is %s", printable(picked.ID), printable(picked.Label))
			}
			if err = needAutoAllow(c, "--always"); err != nil {
				return err
			}
			if !runningEnhanced(r) {
				return fmt.Errorf("--always requires a running Enhanced session. Omit --always to answer %s once", id)
			}
			if !domain.AutoAllowToolKind(it.Request.ToolKind) {
				return fmt.Errorf("--always goes with a request to use a tool; %s is not one Cloudfield answers for you, such as a plan or other change of mode, which is asked every time", id)
			}
			if !uniqueAllow(it.Request.Options, picked.ID) {
				return fmt.Errorf("--always requires a single allow once option with a unique, nonblank id")
			}
			params.Always = protocol.AlwaysSession
		}
		var res protocol.RunInputRespondResult
		if err = c.Call(protocol.MethodRunInputRespond, params, &res); err != nil {
			return controlHeld(r.ID, err)
		}
		if res.Status == protocol.RunInputRespondAlreadyAnswered {
			_, err = fmt.Fprintf(w, "session %s %s %s: already answered\n", r.ID, it.Kind, id)
			if err == nil && always {
				_, err = fmt.Fprintf(w, named("This call did not turn Always allow on: it goes with an answer you gave. cloudfield sessions %s shows whether it is on; cloudfield session set %s --permission-prompts allow turns it on\n"), r.ID, r.ID)
			}
			return err
		}
		if _, err = fmt.Fprintf(w, "session %s %s %s: answered %s (%s)\n", r.ID, it.Kind, id, picked.ID, printable(picked.Label)); err != nil || !always {
			return err
		}
		_, err = fmt.Fprintf(w, named("Cloudfield now allows requests to use a tool for you in this session and every subsession under it, replacing a subsession's own choice; sudo requests, plan approvals and questions still ask. cloudfield session set %s --permission-prompts ask turns it off\n"), r.ID)
		return err
	}
	return fmt.Errorf(named("session %s's %s is not answered with cloudfield answer:\n%s"), r.ID, it.Kind, strings.Join(needLines(*it, r), "\n"))
}
