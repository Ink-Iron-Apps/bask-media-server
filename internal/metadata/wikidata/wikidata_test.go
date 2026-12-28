package wikidata_test

import (
	"context"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/inknironapps/bask-media-server/internal/metadata/wikidata"
)

func TestGroupsKeepsSeriesAndUniversesAndDropsLists(t *testing.T) {
	const at = "http://www.wikidata.org/entity/"
	var asked []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		question := r.FormValue("query")
		asked = append(asked, question)
		switch {
		case strings.Contains(question, "rdfs:label"):
			io.WriteString(w, "group,name,kinds\r\n"+
				at+"Q1,Thor,"+at+"Q24856\r\n"+
				at+"Q2,list of Pixar films,"+at+"Q13406463\r\n"+
				at+"Q3,Phase Two,"+at+"Q24856 "+at+"Q431289\r\n"+
				at+"Q4,Marvel,"+at+"Q196600 "+at+"Q431289\r\n")
		case strings.Contains(question, "P179"):
			io.WriteString(w, "id,group,order\r\n10195,"+at+"Q1,1\r\n76338,"+at+"Q1,\r\n10195,"+at+"Q2,7\r\n10195,"+at+"Q3,1\r\n")
		default:
			// Two columns were asked for as three, the last never bound.
			io.WriteString(w, "id,group,order\r\n10195,"+at+"Q4,\r\n")
		}
	}))
	defer server.Close()

	client := &wikidata.Client{Endpoint: server.URL}
	groups, err := client.Groups(context.Background(), []wikidata.Title{
		{ID: "10195"}, {ID: "76338"}, {ID: `1" } DROP`},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(groups) != 2 || groups[0].Name != "Thor" || groups[0].Universe || groups[1].Name != "Marvel" || !groups[1].Universe {
		t.Fatalf("groups = %+v", groups)
	}
	for _, member := range groups[0].Members {
		if want := map[string]float64{"10195": 1, "76338": math.Inf(1)}[member.Title.ID]; member.Order != want {
			t.Errorf("order of %s = %v, want %v", member.Title.ID, member.Order, want)
		}
	}
	for _, question := range asked {
		if strings.Contains(question, "DROP") {
			t.Errorf("something that is not a number was put in the question: %s", question)
		}
	}
}

func TestGroupsReportsARefusal(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "too many", http.StatusTooManyRequests)
	}))
	defer server.Close()
	client := &wikidata.Client{Endpoint: server.URL}
	if _, err := client.Groups(context.Background(), []wikidata.Title{{ID: "1"}}); err == nil {
		t.Fatal("a refusal was taken for an answer")
	}
}
