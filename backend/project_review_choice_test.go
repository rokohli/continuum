package main

import (
	"testing"
	"time"
)

func TestChooseChecklistAsksWhenSeveralMatch(t *testing.T) {
	files := []checklistFile{{path: "docs/checklist.md"}, {path: "work/checklist.txt"}}
	if _, ok := chooseChecklist(files, ""); ok {
		t.Fatal("an empty choice selected a checklist")
	}
	message := checklistChoices("Atlas", files)
	if message != "Which checklist should I update for Atlas? Reply with the number or path.\n1. docs/checklist.md\n2. work/checklist.txt" {
		t.Fatalf("checklist question: %q", message)
	}
	byNumber, ok := chooseChecklist(files, "2")
	byPath, pathOK := chooseChecklist(files, "work/checklist.txt")
	byName, nameOK := chooseChecklist(files, "checklist.md")
	if !ok || !pathOK || !nameOK || byNumber.path != "work/checklist.txt" || byPath.path != byNumber.path || byName.path != "docs/checklist.md" {
		t.Fatalf("checklist selection: %+v %v %+v %v %+v %v", byNumber, ok, byPath, pathOK, byName, nameOK)
	}
	if _, ok = chooseChecklist(files, "3"); ok {
		t.Fatal("an unknown checklist was accepted")
	}
	same := []checklistFile{{path: "checklist.md"}, {path: "decisioncore/checklist.md"}}
	exact, exactOK := chooseChecklist(same, "checklist.md")
	dotted, dottedOK := chooseChecklist(same, "1.")
	labeled, labeledOK := chooseChecklist(same, "1. checklist.md")
	if !exactOK || !dottedOK || !labeledOK || exact.path != "checklist.md" || dotted.path != "checklist.md" || labeled.path != "checklist.md" {
		t.Fatalf("duplicate checklist names: %+v %v %+v %v %+v %v", exact, exactOK, dotted, dottedOK, labeled, labeledOK)
	}
	only := []checklistFile{{path: "work/checklist.md"}}
	chosen, ok := chooseChecklist(only, "")
	if !ok || chosen.path != "work/checklist.md" {
		t.Fatalf("single checklist: %+v %v", chosen, ok)
	}
}

func TestCalendarTimesUsable(t *testing.T) {
	start := time.Now().UTC().Add(2 * time.Hour).Truncate(time.Second)
	usable := action{Start: start.Format(time.RFC3339), End: start.Add(30 * time.Minute).Format(time.RFC3339), Timezone: "UTC"}
	if !calendarTimesUsable(usable) || calendarTimesUsable(action{Start: "invalid", End: "invalid", Timezone: "invalid"}) {
		t.Fatal("project review should replace a calendar time that is not a real future slot")
	}
}
