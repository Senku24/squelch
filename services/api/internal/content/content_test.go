package content

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const repo = "../../../.."

func TestRepositoryContentIsValid(t *testing.T) {
	s, err := Read(filepath.Join(repo, "content"), filepath.Join(repo, "data", "telephony.csv"))
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Lessons) < 2 || len(s.Stamps) < 6 || len(s.Airlines) < 10 {
		t.Fatalf("too little content: %d lessons, %d stamps, %d airlines", len(s.Lessons), len(s.Stamps), len(s.Airlines))
	}
	var united bool
	for _, a := range s.Airlines {
		united = united || (a.ICAO == "UAL" && a.IATA == "UA" && a.Telephony == "UNITED")
	}
	if !united {
		t.Fatal("UAL/UA/UNITED missing from telephony.csv")
	}
}

func TestLessonValidation(t *testing.T) {
	ok := Lesson{ID: "us-x-01", Edition: "US", Track: "t", Ordinal: 1, Title: "T",
		Lines: []Line{{Speaker: "A", Role: "atc", Text: "hi"}, {Quiz: &Quiz{Prompt: "p", Choices: []string{"a", "b"}, AnswerIndex: 1}}}}
	if err := ok.Validate(); err != nil {
		t.Fatal(err)
	}
	for name, mut := range map[string]func(*Lesson){
		"uk audio ok but bad edition": func(l *Lesson) { l.Edition = "FR" },
		"bad role":                    func(l *Lesson) { l.Lines[0].Role = "tower" },
		"answer out of range":         func(l *Lesson) { l.Lines[1].Quiz = &Quiz{Prompt: "p", Choices: []string{"a", "b"}, AnswerIndex: 2} },
		"no lines":                    func(l *Lesson) { l.Lines = nil },
		"bad id":                      func(l *Lesson) { l.ID = "Bad ID" },
	} {
		l := ok
		l.Lines = append([]Line(nil), ok.Lines...)
		mut(&l)
		if l.Validate() == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestReadLessonsChecksFileName(t *testing.T) {
	dir := t.TempDir()
	body := "id: other-id\nedition: US\ntrack: t\nordinal: 1\ntitle: T\nlines:\n  - { speaker: A, role: atc, text: hi }\n"
	if err := os.WriteFile(filepath.Join(dir, "us-x-01.yaml"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadLessons(dir); err == nil || !strings.Contains(err.Error(), "file name") {
		t.Fatalf("err = %v", err)
	}
}

func TestReadTelephonyRejectsBadRows(t *testing.T) {
	if _, err := ReadTelephony(strings.NewReader("telephony,icao,iata,country\nUNITED,UA1,UA,US\n")); err == nil {
		t.Fatal("bad ICAO accepted")
	}
	if _, err := ReadTelephony(strings.NewReader("a,b\n")); err == nil {
		t.Fatal("bad header accepted")
	}
}
