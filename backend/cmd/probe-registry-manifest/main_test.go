package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestTraceBlocksBlobs(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v2/demo/manifests/latest" {
			t.Errorf("unexpected request: %s", r.URL.Path)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	tr := &trace{wire: http.DefaultTransport, Counts: map[string]int{}}
	client := &http.Client{Transport: tr}
	if _, err := client.Get(server.URL + "/v2/demo/blobs/sha256:deadbeef"); err == nil {
		t.Fatal("blob read allowed")
	}
	res, err := client.Head(server.URL + "/v2/demo/manifests/latest")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if tr.Counts["manifest:HEAD"] != 1 || len(tr.Events) != 1 || tr.Events[0].Status != 200 {
		t.Fatal(tr)
	}
}
