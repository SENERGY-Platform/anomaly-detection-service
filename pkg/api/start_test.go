/*
 * Copyright 2026 InfAI (CC SES)
 *
 * Licensed under the Apache License, Version 2.0 (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at
 *
 *    http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

package api

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/SENERGY-Platform/anomaly-detection-service/pkg/configuration"
	"github.com/SENERGY-Platform/anomaly-detection-service/pkg/controller/anomalystore"
	permissions "github.com/SENERGY-Platform/permissions-v2/pkg/client"
)

func freePort(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	return strconv.Itoa(listener.Addr().(*net.TCPAddr).Port)
}

func TestStartRefusesAnIncompleteConfig(t *testing.T) {
	// a free port, so a mistake here cannot be masked by a failure to bind
	port := freePort(t)
	cases := map[string]configuration.Config{
		"without a permissions url": {ApiPort: port},
		"with a blank url":          {ApiPort: port, PermissionsV2Url: "  "},
		"without a port":            {PermissionsV2Url: "http://permv2.permissions:8080"},
		"with a blank port":         {ApiPort: " ", PermissionsV2Url: "http://permv2.permissions:8080"},
	}
	for name, config := range cases {
		t.Run(name, func(t *testing.T) {
			wg := &sync.WaitGroup{}
			ctx, cancel := context.WithCancel(context.Background())
			defer func() { cancel(); wg.Wait() }()
			if err := Start(ctx, wg, config, &storeStub{}, &permissionsStub{}); err == nil {
				t.Error("expected an error")
			}
		})
	}
}

func TestStartServesAndShutsDownWithTheContext(t *testing.T) {
	port := freePort(t)
	wg := &sync.WaitGroup{}
	ctx, cancel := context.WithCancel(context.Background())
	config := configuration.Config{ApiPort: port, PermissionsV2Url: "http://permv2.permissions:8080", LogLevel: "error"}
	if err := Start(ctx, wg, config, &storeStub{}, &permissionsStub{}); err != nil {
		t.Fatal(err)
	}
	resp, err := http.Get("http://127.0.0.1:" + port + "/health")
	if err != nil {
		cancel()
		wg.Wait()
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("expected 200, got %v", resp.StatusCode)
	}
	cancel()
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("the api did not shut down with its context")
	}
	if _, err = http.Get("http://127.0.0.1:" + port + "/health"); err == nil {
		t.Error("the api still answers after shutdown")
	}
}

// TestStartReportsABoundPort pins that a port already in use fails Start rather than only
// appearing in the log, which would leave the service running without its API.
func TestStartReportsABoundPort(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	port := strconv.Itoa(listener.Addr().(*net.TCPAddr).Port)

	wg := &sync.WaitGroup{}
	ctx, cancel := context.WithCancel(context.Background())
	defer func() { cancel(); wg.Wait() }()
	config := configuration.Config{ApiPort: port, PermissionsV2Url: "http://permv2.permissions:8080", LogLevel: "error"}
	if err = Start(ctx, wg, config, &storeStub{}, &permissionsStub{}); err == nil {
		t.Error("expected an error for a port that is already bound")
	}
}

// TestAgainstTheRealPermissionsClient runs the route against permissions-v2's own client rather
// than a stub, so the topic, the permission and the request the client builds are checked too.
func TestAgainstTheRealPermissionsClient(t *testing.T) {
	requests := []*url.URL{}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /accessible/{topic}", func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, r.URL)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode([]string{"d1", "d2"})
	})
	mux.HandleFunc("GET /check/{topic}", func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, r.URL)
		access := map[string]bool{}
		for _, id := range strings.Split(r.URL.Query().Get("ids"), ",") {
			access[id] = id == "d1"
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(access)
	})
	server := httptest.NewServer(mux)
	defer server.Close()

	store := &storeStub{result: []anomalystore.Anomaly{}}
	engine := testEngine(t, store, permissions.New(server.URL))

	t.Run("without named devices it lists what the token may read", func(t *testing.T) {
		requests, store.calls = nil, nil
		recorder := get(t, engine, "/anomalies", testToken)
		if recorder.Code != http.StatusOK {
			t.Fatalf("expected 200, got %v: %v", recorder.Code, recorder.Body.String())
		}
		filter := store.lastFilter(t)
		if filter.DeviceIds == nil || !reflect.DeepEqual(*filter.DeviceIds, []string{"d1", "d2"}) {
			t.Errorf("expected [d1 d2], got %v", filter.DeviceIds)
		}
		if len(requests) != 1 {
			t.Fatalf("expected one upstream request, got %v", requests)
		}
		if requests[0].Path != "/accessible/devices" {
			t.Errorf("expected /accessible/devices, got %v", requests[0].Path)
		}
		if got := requests[0].Query().Get("permissions"); got != "r" {
			t.Errorf("expected the read permission, got %q", got)
		}
		if got := requests[0].Query().Get("limit"); got != "" {
			t.Errorf("expected no limit, got %q", got)
		}
	})

	t.Run("named devices are checked", func(t *testing.T) {
		requests, store.calls = nil, nil
		recorder := get(t, engine, "/anomalies?device_ids=d1,d9", testToken)
		if recorder.Code != http.StatusOK {
			t.Fatalf("expected 200, got %v: %v", recorder.Code, recorder.Body.String())
		}
		filter := store.lastFilter(t)
		if filter.DeviceIds == nil || !reflect.DeepEqual(*filter.DeviceIds, []string{"d1"}) {
			t.Errorf("expected [d1], got %v", filter.DeviceIds)
		}
		if len(requests) != 1 || requests[0].Path != "/check/devices" {
			t.Fatalf("expected one request to /check/devices, got %v", requests)
		}
		if got := requests[0].Query().Get("permissions"); got != "r" {
			t.Errorf("expected the read permission, got %q", got)
		}
	})

	t.Run("an upstream failure does not become an unrestricted read", func(t *testing.T) {
		failing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "permissions-v2 is down", http.StatusServiceUnavailable)
		}))
		defer failing.Close()
		failStore := &storeStub{}
		recorder := get(t, testEngine(t, failStore, permissions.New(failing.URL)), "/anomalies", testToken)
		if recorder.Code != http.StatusInternalServerError {
			t.Errorf("expected 500, got %v", recorder.Code)
		}
		if len(failStore.calls) != 0 {
			t.Errorf("the store was read although permissions-v2 failed: %v", failStore.calls)
		}
	})
}

// TestDoc catches an instance name that no longer matches the generate directive: ReadDoc then
// finds nothing, and the route answers 500 instead of the spec.
func TestDoc(t *testing.T) {
	recorder := get(t, testEngine(t, &storeStub{}, &permissionsStub{}), "/doc", "")
	if recorder.Code != http.StatusOK {
		t.Fatalf("expected 200, got %v: %v", recorder.Code, recorder.Body.String())
	}
	doc := map[string]any{}
	if err := json.Unmarshal(recorder.Body.Bytes(), &doc); err != nil {
		t.Fatalf("the doc is not json: %v", err)
	}
	paths, ok := doc["paths"].(map[string]any)
	if !ok {
		t.Fatalf("the doc has no paths: %v", doc)
	}
	if _, ok = paths["/anomalies"]; !ok {
		t.Errorf("the doc does not describe /anomalies: %v", paths)
	}
	if strings.Contains(recorder.Body.String(), `"host": "",`) {
		t.Error("the empty host was not removed")
	}
}
