package featuremanagement

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Dynatrace/dtctl/internal/client"
	sdkfm "github.com/Dynatrace/dtctl/sdk/api/featuremanagement"
)

func stagesOf(t *testing.T, list ...ReleaseStage) []ReleaseStage {
	t.Helper()
	for i := range list {
		list[i].Version = i + 1
	}
	SortReleaseStages(list)
	return list
}

// --display-order is a position within the stage's type, and the API's
// displayOrder a stored value with ties broken by name: placing a stage
// picks a value between its new neighbours, and renumbers the type only
// when no value fits.
func TestPlaceStage(t *testing.T) {
	tied := stagesOf(t,
		ReleaseStage{Key: "a", Name: "A", Type: "PRODUCTION"},
		ReleaseStage{Key: "b", Name: "B", Type: "PRODUCTION"},
		ReleaseStage{Key: "c", Name: "C", Type: "PRODUCTION"},
		ReleaseStage{Key: "dev", Name: "Dev", Type: "DEVELOPMENT"},
	)
	at := func(key string) ReleaseStage {
		for _, s := range tied {
			if s.Key == key {
				return s
			}
		}
		t.Fatalf("no stage %s", key)
		return ReleaseStage{}
	}

	// c to the top: every value ties with a and sorts after it by name, so
	// the type is renumbered c, a, b and the two others move.
	p, err := placeStage(tied, at("c"), 1, "checkout")
	if err != nil || p.displayOrder != 0 || len(p.moves) != 2 ||
		p.moves[0] != (sdkfm.ReleaseStageOrder{Key: "a", DisplayOrder: 1, Version: 1}) ||
		p.moves[1] != (sdkfm.ReleaseStageOrder{Key: "b", DisplayOrder: 2, Version: 2}) {
		t.Errorf("c to 1: %+v, %v", p, err)
	}

	// a to the bottom: one value after c fits, nothing else moves.
	if p, err = placeStage(tied, at("a"), 3, "checkout"); err != nil || p.displayOrder != 1 || len(p.moves) != 0 {
		t.Errorf("a to 3: %+v, %v", p, err)
	}

	// Already there: the value it has.
	if p, err = placeStage(tied, at("b"), 2, "checkout"); err != nil || p.displayOrder != 0 || len(p.moves) != 0 {
		t.Errorf("b to 2: %+v, %v", p, err)
	}

	// A new stage between gapped neighbours takes a value between them.
	gapped := stagesOf(t,
		ReleaseStage{Key: "eu", Name: "EU", Type: "PRODUCTION", DisplayOrder: 5},
		ReleaseStage{Key: "us", Name: "US", Type: "PRODUCTION", DisplayOrder: 9},
	)
	if p, err = placeStage(gapped, ReleaseStage{Key: "canary", Name: "Canary", Type: "PRODUCTION"}, 2, "checkout"); err != nil || p.displayOrder != 6 || len(p.moves) != 0 {
		t.Errorf("canary to 2: %+v, %v", p, err)
	}

	// Positions run from 1 to the number of stages of the type.
	if _, err = placeStage(tied, at("a"), 4, "checkout"); err == nil || !strings.Contains(err.Error(), "positions run from 1 to 3") {
		t.Errorf("a to 4: %v", err)
	}
	if _, err = placeStage(gapped, ReleaseStage{Key: "canary", Name: "Canary", Type: "PRODUCTION"}, 3, "checkout"); err != nil {
		t.Errorf("a new stage may go last: %v", err)
	}
}

// An update that needs room moves the other stages in one reorder, with the
// versions it read; c already has the value its new place needs, so it is
// not written itself.
func TestUpdateReleaseStage_PositionRenumbers(t *testing.T) {
	stages := []sdkfm.ReleaseStageDetails{
		{Key: "a", Name: "A", Type: "PRODUCTION", Version: 1},
		{Key: "b", Name: "B", Type: "PRODUCTION", Version: 2},
		{Key: "c", Name: "C", Type: "PRODUCTION", Version: 3},
	}
	base := sdkfm.BasePath + "/projects/checkout/release-stages"
	var writes []string
	mux := http.NewServeMux()
	mux.HandleFunc(base, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(sdkfm.ReleaseStageList{Items: stages})
	})
	mux.HandleFunc(base+"/", func(w http.ResponseWriter, r *http.Request) {
		key := strings.TrimPrefix(r.URL.Path, base+"/")
		if r.Method != http.MethodGet {
			b, _ := io.ReadAll(r.Body)
			writes = append(writes, r.Method+" "+key+" "+r.URL.Query().Get("optimistic-locking-version")+" "+string(b))
			_, _ = w.Write([]byte(`{}`))
			return
		}
		for _, s := range stages {
			if s.Key == key {
				_ = json.NewEncoder(w).Encode(s)
				return
			}
		}
		w.WriteHeader(http.StatusNotFound)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	c, err := client.NewForTesting(srv.URL, "test-token")
	if err != nil {
		t.Fatal(err)
	}
	one := 1
	res, err := NewHandler(c).UpdateReleaseStage("checkout", "c", ReleaseStageChange{Position: &one}, WriteOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(res.Moved, ",") != "a,b" || len(writes) != 1 || !res.Changed {
		t.Fatalf("moved %v, writes %v", res.Moved, writes)
	}
	if !strings.HasPrefix(writes[0], "PUT reorder  ") || !strings.Contains(writes[0], `{"key":"a","displayOrder":1,"version":1}`) ||
		!strings.Contains(writes[0], `{"key":"b","displayOrder":2,"version":2}`) {
		t.Errorf("reorder = %s", writes[0])
	}
}

// When the stage's own write fails after the others moved to make room,
// the others are moved back, so a failed update leaves the order as it was.
func TestUpdateReleaseStage_FailedWriteMovesOthersBack(t *testing.T) {
	stages := []sdkfm.ReleaseStageDetails{
		{Key: "a", Name: "A", Type: "PRODUCTION", Version: 1},
		{Key: "b", Name: "B", Type: "PRODUCTION", Version: 2},
		{Key: "c", Name: "C", Type: "PRODUCTION", Version: 3},
	}
	base := sdkfm.BasePath + "/projects/checkout/release-stages"
	var writes []string
	mux := http.NewServeMux()
	mux.HandleFunc(base, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(sdkfm.ReleaseStageList{Items: stages})
	})
	mux.HandleFunc(base+"/", func(w http.ResponseWriter, r *http.Request) {
		key := strings.TrimPrefix(r.URL.Path, base+"/")
		if r.Method != http.MethodGet {
			b, _ := io.ReadAll(r.Body)
			writes = append(writes, r.Method+" "+key+" "+string(b))
			if key == "c" {
				w.WriteHeader(http.StatusConflict)
				_, _ = w.Write([]byte(`{"error":{"code":409,"message":"version mismatch"}}`))
				return
			}
			_, _ = w.Write([]byte(`{}`))
			return
		}
		for _, s := range stages {
			if s.Key == key {
				_ = json.NewEncoder(w).Encode(s)
				return
			}
		}
		w.WriteHeader(http.StatusNotFound)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	c, err := client.NewForTesting(srv.URL, "test-token")
	if err != nil {
		t.Fatal(err)
	}
	one, name := 1, "C2"
	if _, err := NewHandler(c).UpdateReleaseStage("checkout", "c", ReleaseStageChange{Position: &one, Name: &name}, WriteOptions{}); err == nil {
		t.Fatal("expected the conflict")
	}
	if len(writes) != 3 || !strings.HasPrefix(writes[0], "PUT reorder ") || !strings.HasPrefix(writes[1], "PUT c ") || !strings.HasPrefix(writes[2], "PUT reorder ") {
		t.Fatalf("writes = %v", writes)
	}
	if !strings.Contains(writes[2], `{"key":"a","displayOrder":0,"version":1}`) || !strings.Contains(writes[2], `{"key":"b","displayOrder":0,"version":2}`) {
		t.Errorf("move back = %s", writes[2])
	}
}
