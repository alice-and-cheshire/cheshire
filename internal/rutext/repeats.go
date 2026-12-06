package rutext

import "strings"

// CollapseRepeats removes consecutive repeats of a sentence if there are n or more of them: that is how
// the recogniser's decoder loops on the prompt («Алиса, громкость 80.» six times in a row).
// Fewer than n repeats are ordinary speech («Нет. Нет.»), and the text is returned as is.
func CollapseRepeats(text string, n int) string {
	parts := SplitSentences(text)
	if len(parts) < n {
		return text
	}
	var out []string
	collapsed := false
	for i := 0; i < len(parts); {
		j := i + 1
		for j < len(parts) && sameSentence(parts[i], parts[j]) {
			j++
		}
		out = append(out, parts[i])
		if j-i >= n {
			collapsed = true
		} else {
			out = append(out, parts[i+1:j]...)
		}
		i = j
	}
	if !collapsed {
		return text
	}
	return strings.Join(out, " ")
}

func sameSentence(a, b string) bool {
	return strings.EqualFold(strings.TrimRight(a, ".!?… "), strings.TrimRight(b, ".!?… "))
}
