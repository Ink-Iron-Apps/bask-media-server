package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestThePublicListenerHasNoAdminInterface(t *testing.T) {
	inner := http.NewServeMux()
	inner.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(strings.ToLower(r.URL.Path), "admin") {
			t.Errorf("%q reached the server", r.URL.Path)
		}
		w.WriteHeader(http.StatusOK)
	})
	outside := httptest.NewServer(withoutAdmin(inner))
	defer outside.Close()

	for _, path := range []string{
		"/admin", "/admin/", "/admin/api/users", "//admin/", "/web/../admin/", "/%61dmin/", "/./admin/api/login",
	} {
		res, err := http.Get(outside.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != http.StatusNotFound {
			t.Errorf("%s answered %d", path, res.StatusCode)
		}
	}
	res, err := http.Get(outside.URL + "/identity")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Errorf("/identity answered %d", res.StatusCode)
	}
}
