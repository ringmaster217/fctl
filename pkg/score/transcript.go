package score

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"
)

// MaxToolText caps each tool call's arguments and result in a condensed
// transcript.
const MaxToolText = 2 << 10

// Condense turns a Claude Code stream-json transcript into readable text:
// assistant text in full, each tool call as its name and arguments, its
// result, and the final result line. Lines that are not JSON, and event
// types it does not know, are skipped.
func Condense(transcript []byte) string {
	var b strings.Builder
	sc := bufio.NewScanner(bytes.NewReader(transcript))
	sc.Buffer(make([]byte, 0, 64<<10), 16<<20)
	names := map[string]string{} // tool_use id -> name
	for sc.Scan() {
		var ev struct {
			Type    string `json:"type"`
			Subtype string `json:"subtype"`
			Message struct {
				Content json.RawMessage `json:"content"`
			} `json:"message"`
			Result  string  `json:"result"`
			IsError bool    `json:"is_error"`
			Turns   int     `json:"num_turns"`
			Cost    float64 `json:"total_cost_usd"`
		}
		if json.Unmarshal(sc.Bytes(), &ev) != nil {
			continue
		}
		switch ev.Type {
		case "assistant", "user":
			for _, c := range contentBlocks(ev.Message.Content) {
				switch c.Type {
				case "text":
					if t := strings.TrimSpace(c.Text); t != "" && ev.Type == "assistant" {
						fmt.Fprintf(&b, "assistant: %s\n", t)
					}
				case "tool_use":
					names[c.ID] = c.Name
					fmt.Fprintf(&b, "tool %s: %s\n", c.Name, Cut(compactJSON(c.Input), MaxToolText))
				case "tool_result":
					label := "result"
					if c.IsError {
						label = "error"
					}
					name := names[c.ToolUseID]
					if name == "" {
						name = "tool"
					}
					fmt.Fprintf(&b, "  %s %s: %s\n", name, label, indent(Cut(strings.TrimSpace(resultText(c.Content)), MaxToolText)))
				}
			}
		case "result":
			status := ev.Subtype
			if ev.IsError {
				status += ", error"
			}
			fmt.Fprintf(&b, "final result (%s, %d turns): %s\n", status, ev.Turns, strings.TrimSpace(ev.Result))
		}
	}
	return b.String()
}

type block struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`
	IsError   bool            `json:"is_error"`
}

func contentBlocks(raw json.RawMessage) []block {
	var bs []block
	if json.Unmarshal(raw, &bs) == nil {
		return bs
	}
	var s string
	if json.Unmarshal(raw, &s) == nil && s != "" {
		return []block{{Type: "text", Text: s}}
	}
	return nil
}

// resultText reads a tool result's content: a string, or a list of text
// blocks.
func resultText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var parts []block
	if json.Unmarshal(raw, &parts) == nil {
		var out []string
		for _, p := range parts {
			if p.Type == "text" {
				out = append(out, p.Text)
			} else if p.Type != "" {
				out = append(out, "["+p.Type+"]")
			}
		}
		return strings.Join(out, "\n")
	}
	return string(raw)
}

func compactJSON(raw json.RawMessage) string {
	var buf bytes.Buffer
	if json.Compact(&buf, raw) != nil {
		return string(raw)
	}
	return buf.String()
}

func indent(s string) string { return strings.ReplaceAll(s, "\n", "\n    ") }

// Cut keeps the first n bytes of s (at a rune boundary) and says how much
// was left out.
func Cut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	k := n
	for k > 0 && !utf8.RuneStart(s[k]) {
		k--
	}
	return s[:k] + fmt.Sprintf("…(%d more bytes)", len(s)-k)
}

// keepEnd keeps the last n bytes of s, starting at a line boundary when one
// is near, and returns how many bytes were dropped.
func keepEnd(s string, n int) (string, int) {
	if len(s) <= n {
		return s, 0
	}
	k := len(s) - n
	if i := strings.IndexByte(s[k:], '\n'); i >= 0 && i < 512 {
		k += i + 1
	}
	for k < len(s) && !utf8.RuneStart(s[k]) {
		k++
	}
	return s[k:], k
}

// keepStart keeps the first n bytes of s, ending at a line boundary when
// one is near, and returns how many bytes were dropped.
func keepStart(s string, n int) (string, int) {
	if len(s) <= n {
		return s, 0
	}
	k := n
	if i := strings.LastIndexByte(s[:k], '\n'); i >= 0 && k-i < 512 {
		k = i + 1
	}
	for k > 0 && !utf8.RuneStart(s[k]) {
		k--
	}
	return s[:k], len(s) - k
}
