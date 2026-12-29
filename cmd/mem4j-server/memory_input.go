package main

import (
	"errors"
	"fmt"
	"strings"

	"github.com/nil-park/mem4j/internal/graph"
	"github.com/nil-park/mem4j/internal/memtext"
	"github.com/nil-park/mem4j/internal/remote"
)

// inputCheck normalizes tool arguments and keeps the first problem.
type inputCheck struct{ err error }

func (c *inputCheck) fail(err error) {
	if c.err == nil {
		c.err = err
	}
}

func (c *inputCheck) text(field, value string) string {
	if strings.TrimSpace(value) == "" {
		c.fail(fmt.Errorf("%s cannot be empty", field))
	}
	return memtext.NormalizeText(value)
}

// newKey returns "" when the store has to generate the key.
func (c *inputCheck) newKey(value string) string {
	if value == "" {
		return ""
	}
	return c.text("key", value)
}

func (c *inputCheck) optionalText(field string, value *string) *string {
	if value == nil {
		return nil
	}
	v := c.text(field, *value)
	return &v
}

func (c *inputCheck) texts(field string, values []string) []string {
	if len(values) == 0 {
		c.fail(fmt.Errorf("%s needs at least one value", field))
	}
	return c.optionalTexts(field, values)
}

func (c *inputCheck) optionalTexts(field string, values []string) []string {
	out := make([]string, len(values))
	for i, v := range values {
		out[i] = c.text(field, v)
	}
	return graph.Dedup(out)
}

func (c *inputCheck) occurredAt(value string) string {
	v, err := memtext.NormalizeOccurredAt(value)
	if err != nil {
		c.fail(fmt.Errorf("invalid occurredAt %w", err))
	}
	return v
}

// scopeName rejects a leading '-', which excludes a scope in config.json.
func (c *inputCheck) scopeName(field, value string) string {
	v := c.text(field, value)
	if strings.HasPrefix(strings.TrimSpace(v), "-") {
		c.fail(fmt.Errorf("%s %q must not start with '-'", field, v))
	}
	return v
}

func (c *inputCheck) anyEdit(names string, given ...bool) {
	for _, g := range given {
		if g {
			return
		}
	}
	c.fail(fmt.Errorf("provide at least one of %s", names))
}

type recallParams struct {
	query     string
	threshold float64
	limit     int
}

func (c *inputCheck) recall(in remote.RecallOptions) recallParams {
	p := recallParams{query: c.text("query", in.Query), threshold: graph.DefaultThreshold, limit: graph.DefaultLimit}
	if in.Threshold != nil {
		p.threshold = *in.Threshold
	}
	if in.Limit != nil {
		p.limit = *in.Limit
	}
	if p.threshold < -1 || p.threshold > 1 {
		c.fail(errors.New("threshold must be between -1 and 1"))
	}
	if p.limit < 1 {
		c.fail(errors.New("limit must be at least 1"))
	}
	return p
}
