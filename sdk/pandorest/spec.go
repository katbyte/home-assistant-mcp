package main

import (
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
)

// spec reads a checkout of Home Assistant, writes what it found under dir as the list of methods pandorest reads, and says how much of it
// the source described.
func spec(args []string, dir string, out io.Writer) error {
	if len(args) != 1 {
		return errors.New("name the checkout of Home Assistant to read: spec ../core")
	}

	s, err := readCommands(args[0])
	if err != nil {
		return err
	}

	fields, described, admin := 0, 0, 0
	groups := map[string]int{}
	for _, c := range s.commands {
		group, _, _ := strings.Cut(c.Name, "/")
		groups[group]++

		if c.Admin {
			admin++
		}
		for _, f := range c.Fields {
			fields++
			if f.Schema.known() {
				described++
			}
		}
	}

	_, _ = fmt.Fprintf(out, "%d socket commands in %d groups, %d for administrators only\n", len(s.commands), len(groups), admin)
	_, _ = fmt.Fprintf(out, "%d fields, %d of them described by the source\n", fields, described)

	list, err := s.write(dir)
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintf(out, "%d commands answer a shape seen from a real Home Assistant, the rest whatever they answer\n", s.answered)
	_, _ = fmt.Fprintf(out, "wrote %s\n", list)

	// the web API is read too, and counted, ahead of a client being generated for it
	views, err := readViews(args[0])
	if err != nil {
		return err
	}
	open, verbs := 0, 0
	for _, v := range views {
		verbs += len(v.Verbs)
		if v.Open {
			open++
		}
	}
	_, _ = fmt.Fprintf(out, "%d addresses of the web API answering %d verbs, %d of them without a login\n", len(views), verbs, open)

	release, err := s.release()
	if err != nil {
		return err
	}
	file, typed, err := writeWeb(views, release, dir)
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintf(out, "%d of them answer a shape seen from a real Home Assistant\n", typed)
	_, _ = fmt.Fprintf(out, "wrote %s\n", file)

	names := slices.SortedFunc(maps.Keys(s.unread), func(a, b string) int { return s.unread[b] - s.unread[a] })
	for _, name := range names {
		_, _ = fmt.Fprintf(out, "  not read: %-40s %d\n", name, s.unread[name])
	}

	return nil
}
