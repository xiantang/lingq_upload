package candidate

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
)

func TestParseMetadataFixtures(t *testing.T) {
	for _, name := range []string{"legacy", "partial", "complete"} {
		t.Run(name, func(t *testing.T) {
			data, err := os.ReadFile("testdata/" + name + ".json")
			if err != nil {
				t.Fatal(err)
			}
			doc, err := Parse(data)
			if err != nil {
				t.Fatal(err)
			}
			c := doc.Candidate
			switch name {
			case "legacy":
				if c != nil || doc.Title != "The Lantern - Taylor Reed" || doc.Author != "Taylor Reed" ||
					doc.Description != "A fictional voyage." || doc.Level != "Intermediate 1" ||
					doc.Source != "English-e-reader" || !reflect.DeepEqual(doc.Tags, []string{"adventure"}) {
					t.Fatalf("unexpected legacy record: %+v", doc)
				}
			case "partial":
				if c == nil || c.Recording != nil || c.Quality == nil || c.Quality.Audio != nil ||
					c.Quality.Text == nil || *c.Quality.Text != 0 || len(c.Popularity) != 2 ||
					c.Popularity[0].Value == nil || *c.Popularity[0].Value != 0 ||
					c.Popularity[1].Value != nil || c.Policy.Allowed != nil {
					t.Fatalf("lost unknown vs zero: %+v", c)
				}
			case "complete":
				if c == nil || c.Work == nil || c.Edition == nil || c.Recording == nil ||
					len(c.Recording.Chapters) != 1 || c.Recording.Chapters[0].MP3URL == "" ||
					c.SourceIDs == nil || c.SourceIDs.Gutenberg != "0001" ||
					c.Catalog.Status != "clear" || len(c.Assets) != 5 || len(c.Assets[0].Evidence) != 1 {
					t.Fatalf("incomplete typed record: %+v", c)
				}
			}
			b, err := json.Marshal(doc)
			if err != nil {
				t.Fatal(err)
			}
			again, err := Parse(b)
			if err != nil || !reflect.DeepEqual(doc, again) {
				t.Fatalf("round trip changed %s: %v", name, err)
			}
		})
	}
}

func TestParseMetadataKeys(t *testing.T) {
	if _, err := Parse([]byte(`{"title":"x","tags":null,"providerInfo":{"note":"accepted"}}`)); err != nil {
		t.Fatal(err)
	}
	for _, data := range []string{
		`{}`, `null`, `{"title":" "}`, `{"title":"x"}{}`,
		`{"title":"x","title":"y"}`, `{"title":"x","candidate":null}`,
		`{"title":"x","sourceURL":"https://example.org/?token=hidden","SOURCEURL":"https://example.org/"}`,
		`{"title":"x","author":"A","Author":"B"}`,
		`{"title":"x","Candidate":{"version":1,"id":"a","visibility":"private"}}`,
		`{"title":"x","candidate":{},"candidate":{"version":1,"id":"a","visibility":"private"}}`,
		`{"title":"x","candidate":{"version":2,"id":"a","visibility":"private"}}`,
		`{"title":"x","candidate":{"version":1,"id":"../a","visibility":"private"}}`,
		`{"title":"x","candidate":{"version":1,"id":"a","visibility":"published"}}`,
		`{"title":"x","source_url":"https://example.org/?token=hidden","candidate":{"version":1,"id":"a","visibility":"private"}}`,
		`{"title":"x","sourceURL":"https://user:pass@example.org/","candidate":{"version":1,"id":"a","visibility":"private"}}`,
		`{"title":"x","source":"https://example.org/#hidden","candidate":{"version":1,"id":"a","visibility":"private"}}`,
	} {
		if _, err := Parse([]byte(data)); err == nil {
			t.Errorf("accepted invalid document %s", data)
		}
	}
}

func TestRejectInvalidCandidateMetadata(t *testing.T) {
	const prefix = `{"title":"Sample","candidate":{"version":1,"id":"book:1","visibility":"private",`
	for _, field := range []string{
		`"id":"new"`, `"ID":"new"`, `"typo":true`, `"territories":["SG","SG"]`,
		`"territories":["ZZ"]`, `"policy":{"territories":["XX"]}`,
		`"policy":{"url":"https://example.org:9999999"}`,
		`"policy":{"url":"https://example.org:0"}`,
		`"work":{"published_on":"2025-02-29"}`, `"work":{"language":"English"}`,
		`"work":{"authors":[" "]}`, `"edition":{"epub_url":"file:///secret"}`,
		`"edition":{"txt_url":"https://user:pass@example.org/book"}`,
		`"recording":{"duration_seconds":-1}`, `"recording":{"chapters":[{"position":0}]}`,
		`"recording":{"chapters":[{"position":1},{"position":1}]}`,
		`"recording":{"chapters":[{"position":1,"mp3_url":"relative.mp3"}]}`,
		`"source_ids":{"gutenberg":42}`, `"source_ids":{"librivox":"../2"}`,
		`"popularity":[{"source":"a","metric":"views","observed_on":"2025-01-01","value":-1}]`,
		`"popularity":[{"source":"a","metric":"views","observed_on":"2025-02-30"}]`,
		`"popularity":[{"source":"a","metric":"views","observed_on":"2025-01-01","window_days":0}]`,
		`"cefr":{"min":"B1","max":"A2"}`, `"cefr":{"min":"A0","max":"A2"}`,
		`"quality":{"text":101}`, `"quality":{"audio":-1}`,
		`"catalog":{"status":"certain"}`, `"catalog":{"STATUS":"clear"}`,
		`"assets":[{"kind":"audio","path":"../track.mp3"}]`,
		`"assets":[{"kind":"audio","paths":["track.mp3","track.mp3"]}]`,
		`"assets":[{"kind":"cover","paths":["a.jpg","b.jpg"]}]`,
		`"assets":[{"kind":"audio","evidence":[{"url":"https://example.org/?secret=1"}]}]`,
		`"assets":[{"kind":"text","evidence":[{"typo":true}]}]`,
		`"assets":[{"kind":"text","evidence":[{"terms":"one","t\u0065rms":"two"}]}]`,
		`"policy":{"allowed":false,"allowed":true}`,
	} {
		if _, err := Parse([]byte(prefix + field + "}}")); err == nil {
			t.Errorf("accepted invalid candidate field %s", field)
		}
	}
}

func TestDecodeErrorsOmitPrivateInputs(t *testing.T) {
	for _, value := range []string{"private_material", "9999999999999999999999999"} {
		raw := `{"title":"x","candidate":{"version":1,"id":"a","visibility":"private","private_material":"secret"}}`
		if value[0] == '9' {
			raw = `{"title":"x","candidate":{"version":` + value + `,"id":"a","visibility":"private"}}`
		}
		if _, err := Parse([]byte(raw)); err == nil || strings.Contains(err.Error(), value) {
			t.Fatal("decoder accepted or revealed private fields")
		}
	}
}
