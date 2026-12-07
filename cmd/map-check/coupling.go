package main

import (
	"fmt"
	"sort"
	"strings"
)

// Copies written by Skillshare, not edited by hand: a sync must not force a card edit.
var synced = []string{".opencode/", ".skillshare/"}

func hasAnyPrefix(name string, prefixes []string) bool {
	for _, prefix := range prefixes {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}
	return false
}

const (
	reasonMap    = "map file"
	reasonSynced = "synced copy"
)

// exclusion says why a changed file never asks for a card ("" when it does): the map's own files and the synced
// copies. Coupling and lookup share it.
func exclusion(name string) string {
	if strings.HasPrefix(name, mapDir+"/") {
		return reasonMap
	}
	if hasAnyPrefix(name, synced) {
		return reasonSynced
	}
	return ""
}

// uncoupledCards are the cards (file names) whose paths hold a changed file and that the branch did not change
// itself. Changes to the map's own files and to the synced copies never ask for a card.
func uncoupledCards(changed []string, cards []Card) []string {
	mapPrefix := mapDir + "/"
	touched := map[string]bool{}
	files := []string{}
	for _, name := range changed {
		switch exclusion(name) {
		case reasonMap:
			touched[strings.TrimPrefix(name, mapPrefix)] = true
		case "":
			files = append(files, name)
		}
	}
	names := []string{}
	for _, card := range cards {
		if !touched[card.Name] && cardCovers(card, files) {
			names = append(names, card.Name)
		}
	}
	sort.Strings(names)
	return names
}

func cardCovers(card Card, files []string) bool {
	for _, path := range card.Paths {
		for _, file := range files {
			if covers(path, file) {
				return true
			}
		}
	}
	return false
}

// refusal is the stop message for uncoupledCards' result.
func refusal(names []string) string {
	listed := make([]string, len(names))
	for i, name := range names {
		listed[i] = "docs/map/" + name
	}
	return fmt.Sprintf("the branch changes files under the paths of %s without changing the card. Check each card against the "+
		"code: fix what disagrees, or, when it still holds, add a line `Card-checked: docs/map/<card>.md` to a commit message on the branch.", strings.Join(listed, ", "))
}
