package importer

// What the readers of the two formats share.

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/countingticks/openvatra/core/internal/attachments"
	"github.com/countingticks/openvatra/core/internal/run"
)

// maxName is the longest conversation id or model name that is taken over, in characters.
const maxName = 200

// seconds is a Unix time with a fraction; 0 = missing or not a number.
type seconds float64

func (s *seconds) UnmarshalJSON(b []byte) error {
	v, err := strconv.ParseFloat(string(b), 64)
	if err != nil {
		v = 0
	}
	*s = seconds(v)
	return nil
}

// earliest is the first possible time of a conversation.
var earliest = time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)

// ms is s in Unix ms, or 0 when it is missing or can't be: before 2000 or after now.
func (s seconds) ms(now time.Time) int64 {
	ms := math.Round(float64(s) * 1000)
	if ms >= float64(earliest.UnixMilli()) && ms <= float64(now.UnixMilli()) {
		return int64(ms)
	}
	return 0
}

// lenient is json.Unmarshal that leaves out the fields of another type than v's.
func lenient(raw []byte, v any) error {
	err := json.Unmarshal(raw, v)
	var other *json.UnmarshalTypeError
	if errors.As(err, &other) {
		return nil
	}
	return err
}

// conversationID is the first usable of ids, which finds the conversation again in a later import; without one it is
// the content's.
func conversationID(raw []byte, ids ...string) string {
	for _, id := range ids {
		if id != "" && len(id) <= maxName {
			return id
		}
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// message is one that the conversation shows.
type message struct {
	answer      bool     // the assistant's; else the user's
	text, model string   // text "" = it only had files
	left        []string // the names of what isn't imported
	files       []File   // of a user message
	at          int64    // Unix ms; 0 = the export has no possible time
}

// fitted is m with the files that a chat takes, at most room of them; the others are named as not imported.
func (m message) fitted(room int) message {
	var files []File
	left := slices.Clone(m.left)
	for _, f := range m.files {
		if _, err := attachments.TextUpload(f.Name, f.Text); err != nil || len(files) == room {
			left = append(left, cmp.Or(oneLine(f.Name), "file"))
		} else {
			files = append(files, f)
		}
	}
	m.files, m.left = files, left
	return m
}

// shownAs is the message's text with the line that names what was left out.
func (m message) shownAs() string {
	if len(m.left) == 0 {
		return m.text
	}
	line := "_Not imported: " + strings.Join(m.left, ", ") + "_"
	if m.text == "" {
		return line
	}
	return m.text + "\n\n" + line
}

// withTurns makes the turns of chat and its times from the messages shown. created and updated are the conversation's,
// 0 = the export has none; model is what an answer without one gets.
func withTurns(chat Chat, shown []message, created, updated int64, model string, now time.Time) Chat {
	// The chat starts no later than its first message.
	for _, m := range shown {
		if m.at != 0 {
			if created == 0 || m.at < created {
				created = m.at
			}
			break
		}
	}
	chat.Created = cmp.Or(created, updated, now.UnixMilli())

	last := chat.Created // times never go backwards, and a missing one is the one before it
	for len(shown) > 0 {
		var turn Turn
		var questions, answers []string
		asked, room := false, run.MaxAttachments
		for ; len(shown) > 0 && !shown[0].answer; shown = shown[1:] {
			last = max(last, shown[0].at)
			asked, turn.Asked = true, last
			m := shown[0].fitted(room)
			room -= len(m.files)
			if text := m.shownAs(); text != "" {
				questions = append(questions, text)
			}
			turn.Files = append(turn.Files, m.files...)
		}
		for ; len(shown) > 0 && shown[0].answer; shown = shown[1:] {
			last = max(last, shown[0].at)
			answers, turn.Answered = append(answers, shown[0].shownAs()), last
			turn.Model = cmp.Or(turn.Model, shown[0].model)
		}
		if !asked {
			continue // an answer to nothing
		}
		if len(answers) > 0 {
			turn.Model = cmp.Or(turn.Model, model)
		}
		turn.Text, turn.Answer = strings.Join(questions, "\n\n"), strings.Join(answers, "\n\n")
		chat.Turns = append(chat.Turns, turn)
	}
	chat.Updated = max(updated, last)
	return chat
}

// oneLine is s with every run of white space and control characters as one space.
func oneLine(s string) string {
	return strings.Join(strings.FieldsFunc(s, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }), " ")
}

// shortName is s when it can be a model's name, else "".
func shortName(s string) string {
	if s = oneLine(s); utf8.RuneCountInString(s) > maxName {
		return ""
	}
	return s
}
