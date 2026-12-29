package main

import (
	"io"
	"strings"
	"testing"
)

func TestBackDataUsageErrorsBeforeConnecting(t *testing.T) {
	cases := map[string]struct {
		args []string
		want string
	}{
		"entity missing action":       {[]string{"entity"}, "usage:"},
		"entity create missing desc":  {[]string{"entity", "create", "-name", "e"}, "-description"},
		"entity edit missing name":    {[]string{"entity", "edit", "-new-name", "e2"}, "-name"},
		"entity edit no fields":       {[]string{"entity", "edit", "-name", "e"}, "at least one of -new-name or -description"},
		"entity edit empty new-name":  {[]string{"entity", "edit", "-name", "e", "-new-name", ""}, "cannot be empty"},
		"entity edit same new-name":   {[]string{"entity", "edit", "-name", "e", "-new-name", "e"}, "must differ"},
		"entity edit empty desc":      {[]string{"entity", "edit", "-name", "e", "-description", ""}, "cannot be empty"},
		"entity recall no query":      {[]string{"entity", "recall"}, "-query or -file"},
		"entity link reserved rel":    {[]string{"entity", "link", "-from", "a", "-to", "b", "-type", "ABOUT"}, "reserved"},
		"entity link self":            {[]string{"entity", "link", "-from", "a", "-to", "a", "-type", "USES"}, "cannot be the same"},
		"entity neighbors bad depth":  {[]string{"entity", "neighbors", "-name", "a", "-depth", "4"}, "between 1 and 3"},
		"scope link reserved rel":     {[]string{"scope", "link", "-from", "a", "-to", "b", "-type", "APPLIES_IN"}, "reserved"},
		"statement create no title":   {[]string{"statement", "create", "-entity", "e", "-body", "b"}, "-title"},
		"statement create no entity":  {[]string{"statement", "create", "-title", "t", "-body", "b"}, "-entity"},
		"statement edit no fields":    {[]string{"statement", "edit", "-key", "k"}, "at least one of -title, -description, -body, or -file"},
		"statement edit empty title":  {[]string{"statement", "edit", "-key", "k", "-title", ""}, "cannot be empty"},
		"statement edit empty desc":   {[]string{"statement", "edit", "-key", "k", "-description", ""}, "cannot be empty"},
		"statement create empty desc": {[]string{"statement", "create", "-title", "t", "-entity", "e", "-body", "b", "-description", ""}, "cannot be empty"},
		"statement list no entity":    {[]string{"statement", "list"}, "-entity"},
		"event create no occurred-at": {[]string{"event", "create", "-title", "t", "-entity", "e", "-body", "b"}, "-occurred-at"},
		"event create bad date":       {[]string{"event", "create", "-title", "t", "-occurred-at", "bad", "-entity", "e", "-body", "b"}, "invalid -occurred-at"},
		"event edit no fields":        {[]string{"event", "edit", "-key", "k"}, "-occurred-at"},
	}
	for name, tc := range cases {
		args := tc.args
		if len(args) >= 2 {
			args = append([]string{args[0], args[1], "-credentials", "missing.txt"}, args[2:]...)
		}
		err := run(args, strings.NewReader(""), io.Discard, io.Discard)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want it to mention %q", name, err, tc.want)
		}
	}
}

func TestParseEntityEditFlags(t *testing.T) {
	validCases := map[string][]string{
		"rename only":     {"-name", "old", "-new-name", "new"},
		"desc only":       {"-name", "old", "-description", "updated desc"},
		"rename and desc": {"-name", "old", "-new-name", "new", "-description", "updated desc"},
	}
	for name, args := range validCases {
		if _, err := parseEntityEdit(args); err != nil {
			t.Errorf("%s: parseEntityEdit(%v) = %v, want nil", name, args, err)
		}
	}
}
