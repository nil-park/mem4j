package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
)

func parseEntityUse(args []string) (parsedCommand, error) {
	fs, cred := newFlagSet("entity use")
	statePath := fs.String("state", "", "session state file to add entities to")
	var rawNames scopeList
	fs.Var(&rawNames, "name", "entity name to add, repeatable")
	if err := parseFlags(fs, args); err != nil {
		return parsedCommand{}, err
	}
	sp := strings.TrimSpace(*statePath)
	if sp == "" {
		return parsedCommand{}, errors.New("entity use requires -state")
	}
	if len(rawNames) == 0 {
		return parsedCommand{}, errors.New("entity use requires at least one -name")
	}
	for _, raw := range rawNames {
		if strings.TrimSpace(normalizeText(raw)) == "" {
			return parsedCommand{}, errors.New("entity use: -name cannot be empty")
		}
	}
	names := mergeEntitySlices(rawNames, nil)
	return parsedCommand{
		credPath: *cred,
		exec: func(ctx context.Context, s *store, stdout, stderr io.Writer) error {
			missing, err := s.missingEntities(ctx, names)
			if err != nil {
				return err
			}
			if len(missing) > 0 {
				return fmt.Errorf("entity use: unknown entity: %s (check with 'mem4j entity list' or 'mem4j entity recall -query ...')", strings.Join(missing, ", "))
			}
			filterOn := false
			if err := withStateLock(sp, func() error {
				st, err := loadSessionState(sp)
				if err != nil {
					return err
				}
				filterOn = st.EntityFilter
				st.AddedEntities = mergeEntitySlices(st.AddedEntities, names)
				return saveSessionState(sp, st)
			}); err != nil {
				return err
			}
			if !filterOn {
				fmt.Fprintln(stderr, "mem4j: note: session has no default entity filter; all entities are currently searched")
			}
			flags := formatEntityFlags(names)
			fmt.Fprintf(stdout, "added entities: %s\n", strings.Join(names, ", "))
			fmt.Fprintf(stdout, "mem4j statement recall %s -query \"<질의>\"\n", flags)
			fmt.Fprintf(stdout, "mem4j event recall %s -query \"<질의>\"\n", flags)
			return nil
		},
	}, nil
}
