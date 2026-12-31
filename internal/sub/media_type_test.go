package sub

import (
	"testing"

	"github.com/XziXmn/CloudGather/v2/internal/store"
)

func TestSingleVideoMediaTypeAdult(t *testing.T) {
	if !isSingleVideoMediaType("movie") || !isSingleVideoMediaType("adult") || !isSingleVideoMediaType(" ADULT ") {
		t.Fatal("expected movie and adult to be treated as single-video media types")
	}
	if isSingleVideoMediaType("tv") || isSingleVideoMediaType("anime") || isSingleVideoMediaType("variety") || isSingleVideoMediaType("other") || isSingleVideoMediaType("custom_doc") {
		t.Fatal("expected episodic/other/custom types not to be treated as single-video")
	}

	s := store.Subscription{
		Title:     "SampleFeature",
		MediaType: "adult",
		Year:      2026,
	}
	eps := extractEntryEpisodes(s, "SampleFeature.2026.2160p.WEB-DL.mkv")
	if len(eps) != 1 || eps[0] != 1 {
		t.Fatalf("expected adult feature title match to yield [1], got %v", eps)
	}
	if got := normalizeCandidateEpisodes(s, nil); len(got) != 1 || got[0] != 1 {
		t.Fatalf("expected normalizeCandidateEpisodes to yield [1] for adult, got %v", got)
	}
}
