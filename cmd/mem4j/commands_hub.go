package main

import "github.com/nil-park/mem4j/internal/remote"

// The parsers below serve both scopes and entities.

func parseHubList(resource string, args []string) (parsedCommand, error) {
	if err := parseFlags(newFlagSet(resource+" list"), args); err != nil {
		return parsedCommand{}, err
	}
	return callTool(resource+"_list", struct{}{})
}

func parseHubLink(resource, action string, args []string) (parsedCommand, error) {
	fs := newFlagSet(resource + " " + action)
	from := fs.String("from", "", "source hub name")
	to := fs.String("to", "", "target hub name")
	relType := fs.String("type", "", "relationship type in UPPER_SNAKE_CASE (e.g. USES, DEPENDS_ON)")
	if err := parseFlags(fs, args); err != nil {
		return parsedCommand{}, err
	}
	return callTool(resource+"_"+action, remote.HubLinkInput{From: *from, To: *to, Type: *relType})
}

func parseHubNeighbors(resource string, args []string) (parsedCommand, error) {
	fs := newFlagSet(resource + " neighbors")
	name := fs.String("name", "", "starting hub name")
	depth := fs.Int("depth", 1, "traversal depth (1..3)")
	if err := parseFlags(fs, args); err != nil {
		return parsedCommand{}, err
	}
	return callTool(resource+"_neighbors", remote.NeighborsInput{Name: *name, Depth: depth})
}

func parseHubDelete(resource string, args []string) (parsedCommand, error) {
	fs := newFlagSet(resource + " delete")
	name := fs.String("name", "", resource+" name")
	if err := parseFlags(fs, args); err != nil {
		return parsedCommand{}, err
	}
	return callTool(resource+"_delete", remote.NameInput{Name: *name})
}
