// Package rnnt implements the TFLite-independent parts of the local RNNT model:
// the SentencePiece dictionary and greedy decoding. Graph execution is behind
// interfaces, so the algorithm is tested without hardware or weights.
package rnnt

import (
	"bufio"
	"fmt"
	"io"
	"strings"
)

// Dictionary holds the tokens in the line order of subword_dict.txt. The second number in the file is
// a training statistic. The tensor ID is offset by four service values: line
// zero is model ID 4, not ID zero.
type Dictionary struct {
	tokens []string
}

func ReadDictionary(r io.Reader) (Dictionary, error) {
	var d Dictionary
	scanner := bufio.NewScanner(r)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) == 0 {
			continue
		}
		d.tokens = append(d.tokens, fields[0])
	}
	if err := scanner.Err(); err != nil {
		return Dictionary{}, err
	}
	if len(d.tokens) == 0 {
		return Dictionary{}, fmt.Errorf("rnnt: empty dictionary")
	}
	return d, nil
}

func (d Dictionary) Len() int { return len(d.tokens) }

// Token returns the text for a model tensor ID.
func (d Dictionary) Token(id int) (string, bool) {
	index := id - firstDictionaryTokenID
	if index < 0 || index >= len(d.tokens) {
		return "", false
	}
	return d.tokens[index], true
}

// Text joins SentencePiece tokens: ▁ marks the start of a word.
func (d Dictionary) Text(ids []int) (string, error) {
	var b strings.Builder
	for _, id := range ids {
		if id < firstDictionaryTokenID {
			continue
		}
		token, ok := d.Token(id)
		if !ok {
			return "", fmt.Errorf("rnnt: unknown token %d", id)
		}
		if strings.HasPrefix(token, "▁") && b.Len() > 0 {
			b.WriteByte(' ')
		}
		b.WriteString(strings.TrimPrefix(token, "▁"))
	}
	return b.String(), nil
}
