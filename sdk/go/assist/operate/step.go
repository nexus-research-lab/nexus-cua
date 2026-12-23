package operate

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	cua "github.com/nexus-research-lab/nexus-cua/sdk/go"
)

const (
	maxSteps    = 20
	maxChords   = 40
	maxWait     = 5 * time.Second
	maxTyped    = 20
	scrollNotch = 120
)

// Step is one planned move. Coordinates are pixels in the latest Frame image.
type Step struct {
	Do   string   `json:"do"`
	X    *float64 `json:"x,omitempty"`
	Y    *float64 `json:"y,omitempty"`
	ToX  *float64 `json:"to_x,omitempty"`
	ToY  *float64 `json:"to_y,omitempty"`
	Text string   `json:"text,omitempty"`
	// Amount is scroll notches or seconds to wait.
	Amount float64 `json:"amount,omitempty"`
	// Risk is the planner's own statement that the step sends, pays or deletes.
	// Leaving it out never lowers the operator's own check.
	Risk string `json:"risk,omitempty"`

	paste bool
	// direct delivers a click without the user's pointer.
	direct bool
}

func (s Step) pointed() bool {
	switch s.Do {
	case "click", "double_click", "right_click", "hover", "drag", "scroll", "point":
		return true
	}
	return false
}

func (s Step) validate(width, height int) error {
	inside := func(x, y *float64) error {
		if x == nil || y == nil {
			return fmt.Errorf("%s needs x and y", s.Do)
		}
		// The comparisons are written so that NaN fails too.
		if !(*x >= 0 && *y >= 0 && *x < float64(width) && *y < float64(height)) {
			return fmt.Errorf("%s at (%g,%g) is outside the %dx%d image", s.Do, *x, *y, width, height)
		}
		return nil
	}
	if s.pointed() {
		if err := inside(s.X, s.Y); err != nil {
			return err
		}
	}
	switch s.Do {
	case "open":
		if strings.TrimSpace(s.Text) == "" {
			return errors.New("open needs an app name in text")
		}
	case "type":
		if s.Text == "" {
			return errors.New("type needs text")
		}
	case "key":
		_, err := chords(s.Text)
		return err
	case "drag":
		return inside(s.ToX, s.ToY)
	case "point":
		if s.ToX != nil || s.ToY != nil {
			return inside(s.ToX, s.ToY)
		}
	case "scroll":
		if _, _, err := s.scroll(); err != nil {
			return err
		}
	case "wait", "click", "double_click", "right_click", "hover":
	default:
		return fmt.Errorf("unknown step %q", s.Do)
	}
	if math.IsNaN(s.Amount) || s.Amount < 0 || s.Amount > 100 {
		return errors.New("amount must be between 0 and 100")
	}
	return nil
}

func (s Step) scroll() (float64, float64, error) {
	amount := s.Amount
	if amount == 0 {
		amount = 5
	}
	amount = min(amount, 30) * scrollNotch
	switch strings.ToLower(strings.TrimSpace(s.Text)) {
	case "", "down":
		return 0, amount, nil
	case "up":
		return 0, -amount, nil
	case "right":
		return amount, 0, nil
	case "left":
		return -amount, 0, nil
	}
	return 0, 0, fmt.Errorf("scroll direction %q is not up, down, left or right", s.Text)
}

func (s Step) pause() time.Duration {
	seconds := s.Amount
	if seconds == 0 {
		if parsed, err := strconv.ParseFloat(strings.TrimSpace(s.Text), 64); err == nil && parsed > 0 {
			seconds = parsed
		} else {
			seconds = 1
		}
	}
	return min(time.Duration(min(seconds, 60)*float64(time.Second)), maxWait)
}

// chords reads "cmd+s" as one chord and "down down enter" as three.
func chords(text string) ([][]string, error) {
	fields := strings.Fields(strings.ToLower(text))
	if len(fields) == 0 || len(fields) > maxChords {
		return nil, fmt.Errorf("key needs 1 to %d combinations in text", maxChords)
	}
	result := make([][]string, 0, len(fields))
	for _, field := range fields {
		plus := strings.HasSuffix(field, "+")
		keys := strings.Split(strings.TrimSuffix(field, "+"), "+")
		if plus {
			if keys[len(keys)-1] == "" {
				keys = keys[:len(keys)-1]
			}
			keys = append(keys, "+")
		}
		// "shift shift" is one double tap, too quick for two separate steps.
		if last := len(result) - 1; last >= 0 && len(keys) == 1 && lone(keys[0]) && result[last][0] == keys[0] &&
			!slices.ContainsFunc(result[last], func(key string) bool { return key != keys[0] }) {
			result[last] = append(result[last], keys[0])
			continue
		}
		for _, key := range keys {
			if key == "" {
				return nil, fmt.Errorf("key combination %q is not readable", field)
			}
		}
		result = append(result, keys)
	}
	return result, nil
}

func lone(key string) bool {
	switch key {
	case "shift", "ctrl", "control", "alt", "option", "opt", "cmd", "command", "meta", "mod":
		return true
	}
	return false
}

// pasted reports text an app could mangle when typed: input methods,
// completion, automatic indentation and closing brackets all react to single
// keystrokes. Short text is typed, because search fields react to it as well.
func (s Step) pasted() bool {
	return s.Do == "type" && (strings.ContainsAny(s.Text, "\n\t") || utf8.RuneCountInString(s.Text) > maxTyped)
}

// actions expands one step. A key step can hold several chords.
func (s Step) actions(at, to cua.NormalizedPoint) ([]cua.Action, error) {
	click := func(button cua.PointerButton, count uint8) []cua.Action {
		delivery := cua.DeliveryPreferenceForeground
		if s.direct {
			delivery = cua.DeliveryPreferenceBackground
		}
		return []cua.Action{cua.ClickPoint{Point: at, Button: button, Count: count, Delivery: delivery}}
	}
	switch s.Do {
	case "click":
		return click(cua.PointerLeft, 1), nil
	case "double_click":
		return click(cua.PointerLeft, 2), nil
	case "right_click":
		return click(cua.PointerRight, 1), nil
	case "hover":
		return []cua.Action{cua.MovePointer{Point: at, DurationMS: 120}}, nil
	case "drag":
		return []cua.Action{cua.Drag{From: at, To: to, DurationMS: 500}}, nil
	case "scroll":
		x, y, err := s.scroll()
		return []cua.Action{cua.Scroll{Point: at, DeltaX: x, DeltaY: y}}, err
	case "type":
		return []cua.Action{cua.TypeText{Text: cua.NewSensitiveText(s.Text), Paste: s.paste}}, nil
	case "key":
		parsed, err := chords(s.Text)
		if err != nil {
			return nil, err
		}
		result := make([]cua.Action, 0, len(parsed))
		for _, keys := range parsed {
			result = append(result, cua.PressKeys{Keys: keys})
		}
		return result, nil
	}
	return nil, fmt.Errorf("unknown step %q", s.Do)
}

// These labels are deliberately short and literal. The check reads control
// names only and complements the planner's own Risk statement.
var riskyWords = []string{
	"发送", "发布", "付款", "支付", "购买", "下单", "提交订单", "转账", "删除", "清空", "抹掉", "废纸篓",
	"send", "publish", "post", "pay", "buy", "purchase", "place order", "transfer", "delete", "erase", "empty trash", "move to trash",
}

func riskyName(name string) bool {
	name = strings.ToLower(strings.Join(strings.Fields(name), " "))
	if name == "" || utf8.RuneCountInString(name) > 40 {
		return false
	}
	for _, word := range riskyWords {
		index := strings.Index(name, word)
		if index < 0 {
			continue
		}
		if word[0] >= utf8.RuneSelf {
			return true
		}
		before, _ := utf8.DecodeLastRuneInString(name[:index])
		after, _ := utf8.DecodeRuneInString(name[index+len(word):])
		// An empty side decodes to RuneError, which is not a letter.
		if !unicode.IsLetter(before) && !unicode.IsLetter(after) {
			return true
		}
	}
	return false
}
