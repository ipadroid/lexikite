package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestLocalDictionary(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "ecdict.csv")
	data := "word,phonetic,definition,translation\napple,ˈæpl,fruit,苹果\neat,iːt,consume,吃\n"
	if err := os.WriteFile(file, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	d, err := openDictionary(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	result, err := d.lookup("Apple, eat apple and Zogwizzle.")
	if err != nil || !result.Installed || len(result.Entries) != 4 {
		t.Fatal(result, err)
	}
	if result.Entries[0].Meaning != "苹果" || !result.Entries[0].Found || result.Entries[3].Found {
		t.Fatal(result)
	}
	again, err := openDictionary(dir)
	if err != nil {
		t.Fatal(err)
	}
	again.Close()
	if err = os.WriteFile(file, []byte("broken,csv\na,b\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = openDictionary(dir); err == nil {
		t.Fatal("bad import accepted")
	}
	old, err := d.lookup("apple")
	if err != nil || old.Entries[0].Meaning != "苹果" {
		t.Fatal("dictionary lost after failed import")
	}
	mux := http.NewServeMux()
	d.routes(mux, "/api")
	r := httptest.NewRecorder()
	mux.ServeHTTP(r, httptest.NewRequest("GET", "/api/dictionary?text=123", nil))
	if r.Code != 400 {
		t.Fatal("non-English query accepted")
	}
}
func TestDictionaryWithoutInstall(t *testing.T) {
	var d *dictionary
	r, err := d.lookup("apple")
	if err != nil || r.Installed || r.Entries[0].Found {
		t.Fatal(r, err)
	}
}
