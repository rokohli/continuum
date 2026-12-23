package main

import (
	"encoding/json"
	"net/http/httptest"
	"testing"
)

func TestHealthEndpointsExposeRevision(t *testing.T) {
	t.Setenv("CONTINUUM_REVISION", "abc1234")
	t.Setenv("CONTINUUM_BUILD_TIME", "2026-12-21T00:00:00Z")

	a := &app{origin: "http://localhost:3000", apiOrigin: "http://localhost:8080"}
	router := a.routes()

	req := httptest.NewRequest("GET", "/health/live", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("expected 200 from /health/live, got %d", rec.Code)
	}
	var live map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &live); err != nil {
		t.Fatalf("decode /health/live: %v", err)
	}
	if live["ok"] != true {
		t.Fatalf("expected ok=true, got %v", live["ok"])
	}
	if live["revision"] != "abc1234" {
		t.Fatalf("expected revision abc1234, got %v", live["revision"])
	}
	if live["build_time"] != "2026-12-21T00:00:00Z" {
		t.Fatalf("expected build_time, got %v", live["build_time"])
	}

	readyReq := httptest.NewRequest("GET", "/health/ready", nil)
	readyRec := httptest.NewRecorder()
	router.ServeHTTP(readyRec, readyReq)
	if readyRec.Code != 503 {
		t.Fatalf("expected 503 from /health/ready without db, got %d", readyRec.Code)
	}

	apiLiveReq := httptest.NewRequest("GET", "/api/health/live", nil)
	apiLiveRec := httptest.NewRecorder()
	router.ServeHTTP(apiLiveRec, apiLiveReq)
	if apiLiveRec.Code != 200 {
		t.Fatalf("expected 200 from /api/health/live, got %d", apiLiveRec.Code)
	}
}
