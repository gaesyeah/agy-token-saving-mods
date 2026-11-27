package effort

import (
	"regexp"
	"strings"
)

var Order = []string{"low", "medium", "high", "xhigh", "max"}

var Names = map[string]string{
	"low":    "Low",
	"medium": "Medium",
	"high":   "High",
	"xhigh":  "Extra high",
	"max":    "Max",
}

var (
	nonAlphaRe = regexp.MustCompile(`[^a-z]`)
	suffixRe   = regexp.MustCompile(`(?i)-(low|medium|high|xhigh|max)$`)
)

func Normalize(s string) string {
	t := nonAlphaRe.ReplaceAllString(strings.ToLower(s), "")
	if t == "extrahigh" || t == "xhigh" {
		return "xhigh"
	}
	for _, lvl := range Order {
		if t == lvl {
			return lvl
		}
	}
	return ""
}

func Index(lvl string) int {
	n := Normalize(lvl)
	for i, l := range Order {
		if l == n {
			return i
		}
	}
	return -1
}

func ExtractFromModelID(modelID string) string {
	m := suffixRe.FindStringSubmatch(strings.TrimSpace(modelID))
	if len(m) < 2 {
		return ""
	}
	return strings.ToLower(m[1])
}

func StripFromModelID(modelID string) string {
	return suffixRe.ReplaceAllString(strings.TrimSpace(modelID), "")
}
