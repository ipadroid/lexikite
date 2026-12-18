package main

import (
	"encoding/json"
	"os"
	"testing"
)

func TestClozeContract(t *testing.T) {
	data, err := os.ReadFile("../../testdata/cloze_contract.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name     string `json:"name"`
		Card     Card   `json:"card"`
		Expected string `json:"expected"`
	}
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	for _, tc := range cases {
		t.Run(tc.Name, func(t *testing.T) {
			if got := practiceCloze(tc.Card); got != tc.Expected {
				t.Errorf("practiceCloze() = %q, want %q", got, tc.Expected)
			}
		})
	}
}
