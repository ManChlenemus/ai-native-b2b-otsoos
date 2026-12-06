package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"
)

type fact struct {
	Key  string `json:"key"`
	Text string `json:"text"`
}

// All writers acquire the same OS lock before reading and replacing the file.
func userFacts(remember, forget, text string) ([]fact, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return nil, err
	}
	dir := filepath.Join(base, "otsoos", "agent-shell")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "facts.json")
	lock, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	defer lock.Close()
	if err := lockSession(lock); err != nil {
		return nil, fmt.Errorf("user memory busy: %w", err)
	}
	values := map[string]string{}
	data, err := os.ReadFile(path)
	if err == nil {
		if err = json.Unmarshal(data, &values); err != nil || values == nil {
			return nil, fmt.Errorf("invalid user memory file %s", path)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	switch {
	case remember != "":
		if strings.TrimSpace(remember) == "" || len(remember) > 256 || strings.TrimSpace(text) == "" || len(text) > 4096 {
			return nil, fmt.Errorf("provide a key (1-256 bytes) and fact text (1-4096 bytes)")
		}
		values[remember] = text
	case forget != "":
		if _, ok := values[forget]; !ok {
			return nil, fmt.Errorf("unknown fact %q", forget)
		}
		delete(values, forget)
	}
	if remember != "" || forget != "" {
		return nil, writeSnapshot(path, values)
	}
	facts := make([]fact, 0, len(values))
	for key, text := range values {
		facts = append(facts, fact{key, text})
	}
	sort.Slice(facts, func(i, j int) bool { return facts[i].Key < facts[j].Key })
	return facts, nil
}

func terms(s string) map[string]float64 {
	counts := map[string]float64{}
	for _, word := range strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsNumber(r) }) {
		counts[word]++
	}
	return counts
}

// Rank sparse TF-IDF vectors by cosine similarity; the query norm is constant.
func rankedFacts(facts []fact, query string) []string {
	vectors := make([]map[string]float64, len(facts))
	frequency := map[string]int{}
	for i, f := range facts {
		vectors[i] = terms(f.Key + " " + f.Text)
		for term := range vectors[i] {
			frequency[term]++
		}
	}
	q := terms(query)
	type match struct {
		value string
		score float64
	}
	matches := make([]match, len(facts))
	for i, v := range vectors {
		var dot, norm float64
		for term, count := range v {
			idf := 1 + math.Log(float64(1+len(facts))/float64(1+frequency[term]))
			weight := count * idf
			norm += weight * weight
			dot += weight * q[term] * idf
		}
		if norm > 0 {
			dot /= math.Sqrt(norm)
		}
		matches[i] = match{facts[i].Key + ": " + facts[i].Text, dot}
	}
	sort.SliceStable(matches, func(i, j int) bool { return matches[i].score > matches[j].score })
	result := make([]string, len(matches))
	for i, m := range matches {
		result[i] = m.value
	}
	return result
}
