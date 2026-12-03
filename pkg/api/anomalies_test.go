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
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/SENERGY-Platform/anomaly-detection-service/pkg/configuration"
	"github.com/SENERGY-Platform/anomaly-detection-service/pkg/controller/anomalystore"
	permissions "github.com/SENERGY-Platform/permissions-v2/pkg/client"
	"github.com/gin-gonic/gin"
)

const testToken = "Bearer test-token"

type storeStub struct {
	calls   []anomalystore.AnomalyFilter
	result  []anomalystore.Anomaly
	total   int64
	failErr error
}

func (this *storeStub) ListAnomalies(_ context.Context, filter anomalystore.AnomalyFilter) ([]anomalystore.Anomaly, int64, error) {
	this.calls = append(this.calls, filter)
	if this.failErr != nil {
		return nil, 0, this.failErr
	}
	return this.result, this.total, nil
}

func (this *storeStub) lastFilter(t *testing.T) anomalystore.AnomalyFilter {
	t.Helper()
	if len(this.calls) != 1 {
		t.Fatalf("expected exactly one store call, got %v", len(this.calls))
	}
	return this.calls[0]
}

type permissionsStub struct {
	// accessible is what the token may read when the caller named no device.
	accessible []string
	// allow decides a named device; a device missing from the map is denied.
	allow map[string]bool

	checkedBatches [][]string
	listCalls      int
	listOptions    []permissions.ListOptions

	err         error
	code        int
	failInBatch int
}

func (this *permissionsStub) CheckMultiplePermissionsContext(_ context.Context, _ string, topicId string, ids []string, _ ...permissions.Permission) (map[string]bool, error, int) {
	this.checkedBatches = append(this.checkedBatches, append([]string{}, ids...))
	if this.err != nil && len(this.checkedBatches) >= this.failAfter() {
		return nil, this.err, this.code
	}
	if topicId != devicesTopic {
		return nil, fmt.Errorf("unexpected topic %v", topicId), http.StatusInternalServerError
	}
	access := map[string]bool{}
	for _, id := range ids {
		if this.allow[id] {
			access[id] = true
		}
	}
	return access, nil, http.StatusOK
}

// failAfter lets a stub fail only in a later batch, so a test can show that a partial result is
// not returned as a complete one.
func (this *permissionsStub) failAfter() int {
	if this.failInBatch > 0 {
		return this.failInBatch
	}
	return 1
}

func (this *permissionsStub) ListAccessibleResourceIdsContext(_ context.Context, _ string, topicId string, options permissions.ListOptions, _ ...permissions.Permission) ([]string, error, int) {
	this.listCalls++
	this.listOptions = append(this.listOptions, options)
	if this.err != nil {
		return nil, this.err, this.code
	}
	if topicId != devicesTopic {
		return nil, fmt.Errorf("unexpected topic %v", topicId), http.StatusInternalServerError
	}
	return this.accessible, nil, http.StatusOK
}

func testEngine(t *testing.T, store Store, perm Permissions) *gin.Engine {
	t.Helper()
	engine, err := New(configuration.Config{LogLevel: "error"}, store, perm)
	if err != nil {
		t.Fatal(err)
	}
	return engine
}

func get(t *testing.T, engine *gin.Engine, target string, token string) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(http.MethodGet, target, nil)
	if token != "" {
		request.Header.Set("Authorization", token)
	}
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, request)
	return recorder
}

func decodeResponse(t *testing.T, recorder *httptest.ResponseRecorder) AnomaliesResponse {
	t.Helper()
	result := AnomaliesResponse{}
	if err := json.Unmarshal(recorder.Body.Bytes(), &result); err != nil {
		t.Fatalf("unable to decode %q: %v", recorder.Body.String(), err)
	}
	return result
}

func TestNewRefusesWithoutPermissions(t *testing.T) {
	if _, err := New(configuration.Config{}, &storeStub{}, nil); err == nil {
		t.Error("expected an error without a permissions client")
	}
	if _, err := New(configuration.Config{}, nil, &permissionsStub{}); err == nil {
		t.Error("expected an error without a store")
	}
}

func TestHealth(t *testing.T) {
	recorder := get(t, testEngine(t, &storeStub{}, &permissionsStub{}), "/health", "")
	if recorder.Code != http.StatusOK {
		t.Errorf("expected 200, got %v", recorder.Code)
	}
}

func TestListAnomaliesWithoutTokenIsUnauthorized(t *testing.T) {
	for name, token := range map[string]string{"no header": "", "blank header": "   "} {
		t.Run(name, func(t *testing.T) {
			store, perm := &storeStub{}, &permissionsStub{accessible: []string{"d1"}}
			recorder := get(t, testEngine(t, store, perm), "/anomalies", token)
			if recorder.Code != http.StatusUnauthorized {
				t.Errorf("expected 401, got %v", recorder.Code)
			}
			if len(store.calls) != 0 {
				t.Errorf("the store was read without a token: %v", store.calls)
			}
			if perm.listCalls != 0 {
				t.Error("permissions were asked without a token")
			}
		})
	}
}

// TestListAnomaliesWithoutAccessibleDevicesReturnsNothing is the case this route exists to get
// right: a token that may read no device must see no anomaly, and the restriction handed to the
// store must be set and empty rather than absent.
func TestListAnomaliesWithoutAccessibleDevicesReturnsNothing(t *testing.T) {
	cases := map[string][]string{
		"empty list":     {},
		"nil list":       nil,
		"list of blanks": {"", ""},
	}
	for name, accessible := range cases {
		t.Run(name, func(t *testing.T) {
			store := &storeStub{result: []anomalystore.Anomaly{}, total: 0}
			perm := &permissionsStub{accessible: accessible}
			recorder := get(t, testEngine(t, store, perm), "/anomalies", testToken)
			if recorder.Code != http.StatusOK {
				t.Fatalf("expected 200, got %v: %v", recorder.Code, recorder.Body.String())
			}
			filter := store.lastFilter(t)
			if filter.DeviceIds == nil {
				t.Fatal("the device restriction was not set, so the store would return every stored anomaly")
			}
			if len(*filter.DeviceIds) != 0 {
				t.Errorf("expected an empty restriction, got %v", *filter.DeviceIds)
			}
			body := decodeResponse(t, recorder)
			if body.Total != 0 || len(body.Anomalies) != 0 {
				t.Errorf("expected an empty result, got %#v", body)
			}
		})
	}
}

func TestListAnomaliesRestrictsToAccessibleDevices(t *testing.T) {
	store := &storeStub{result: []anomalystore.Anomaly{{Device: "d1", Handler: "h1", UnixTimestamp: 7}}, total: 1}
	perm := &permissionsStub{accessible: []string{"d1"}}
	recorder := get(t, testEngine(t, store, perm), "/anomalies", testToken)
	if recorder.Code != http.StatusOK {
		t.Fatalf("expected 200, got %v: %v", recorder.Code, recorder.Body.String())
	}
	filter := store.lastFilter(t)
	if filter.DeviceIds == nil || !reflect.DeepEqual(*filter.DeviceIds, []string{"d1"}) {
		t.Errorf("expected the restriction [d1], got %v", filter.DeviceIds)
	}
	// ListOptions{} is unlimited in permissions-v2 v1.2.1; a limit here would silently hide
	// the devices beyond the first page.
	if perm.listCalls != 1 {
		t.Fatalf("expected one list call, got %v", perm.listCalls)
	}
	if !reflect.DeepEqual(perm.listOptions[0], permissions.ListOptions{}) {
		t.Errorf("expected unrestricted list options, got %#v", perm.listOptions[0])
	}
	body := decodeResponse(t, recorder)
	if body.Total != 1 || len(body.Anomalies) != 1 || body.Anomalies[0].Device != "d1" {
		t.Errorf("unexpected body %#v", body)
	}
}

func TestListAnomaliesDropsDeviceIdsTheTokenMayNotRead(t *testing.T) {
	store := &storeStub{result: []anomalystore.Anomaly{}}
	perm := &permissionsStub{allow: map[string]bool{"d1": true}}
	recorder := get(t, testEngine(t, store, perm), "/anomalies?device_ids=d1,d2,d3", testToken)
	if recorder.Code != http.StatusOK {
		t.Fatalf("expected 200, got %v: %v", recorder.Code, recorder.Body.String())
	}
	filter := store.lastFilter(t)
	if filter.DeviceIds == nil || !reflect.DeepEqual(*filter.DeviceIds, []string{"d1"}) {
		t.Fatalf("expected the restriction [d1], got %v", filter.DeviceIds)
	}
	// the response must not say which devices exist or how many were dropped
	for _, denied := range []string{"d2", "d3"} {
		if strings.Contains(recorder.Body.String(), denied) {
			t.Errorf("the response names the denied device %v: %v", denied, recorder.Body.String())
		}
	}
	if perm.listCalls != 0 {
		t.Error("named devices must be checked, not listed")
	}
}

func TestListAnomaliesWithOnlyDeniedDeviceIdsReturnsNothing(t *testing.T) {
	store := &storeStub{result: []anomalystore.Anomaly{}}
	perm := &permissionsStub{allow: map[string]bool{}}
	recorder := get(t, testEngine(t, store, perm), "/anomalies?device_ids=d1,d2", testToken)
	if recorder.Code != http.StatusOK {
		t.Fatalf("expected 200, got %v: %v", recorder.Code, recorder.Body.String())
	}
	filter := store.lastFilter(t)
	if filter.DeviceIds == nil {
		t.Fatal("the device restriction was not set, so the store would return every stored anomaly")
	}
	if len(*filter.DeviceIds) != 0 {
		t.Errorf("expected an empty restriction, got %v", *filter.DeviceIds)
	}
}

// TestListAnomaliesPermissionErrorNeverFallsBackToUnfiltered pins the other half of the same
// rule: when permissions-v2 cannot answer, the request fails. It must not run unrestricted.
func TestListAnomaliesPermissionErrorNeverFallsBackToUnfiltered(t *testing.T) {
	cases := map[string]struct {
		code   int
		expect int
	}{
		"unauthorized":            {code: http.StatusUnauthorized, expect: http.StatusUnauthorized},
		"forbidden":               {code: http.StatusForbidden, expect: http.StatusForbidden},
		"upstream server error":   {code: http.StatusInternalServerError, expect: http.StatusInternalServerError},
		"bad gateway":             {code: http.StatusBadGateway, expect: http.StatusInternalServerError},
		"no code at all":          {code: 0, expect: http.StatusInternalServerError},
		"a success code with err": {code: http.StatusOK, expect: http.StatusInternalServerError},
	}
	for name, c := range cases {
		for _, target := range []string{"/anomalies", "/anomalies?device_ids=d1"} {
			t.Run(name+" "+target, func(t *testing.T) {
				store := &storeStub{}
				perm := &permissionsStub{err: errors.New("permissions-v2 at http://permv2.permissions:8080 said no"), code: c.code}
				recorder := get(t, testEngine(t, store, perm), target, testToken)
				if recorder.Code != c.expect {
					t.Errorf("expected %v, got %v", c.expect, recorder.Code)
				}
				if len(store.calls) != 0 {
					t.Errorf("the store was read although the permission check failed: %v", store.calls)
				}
				if strings.Contains(recorder.Body.String(), "permv2.permissions") {
					t.Errorf("the response leaks the upstream error: %v", recorder.Body.String())
				}
			})
		}
	}
}

func TestListAnomaliesBatchesThePermissionCheck(t *testing.T) {
	ids := make([]string, 250)
	for i := range ids {
		ids[i] = fmt.Sprintf("d%03d", i)
	}
	allow := map[string]bool{ids[0]: true, ids[249]: true}
	store := &storeStub{result: []anomalystore.Anomaly{}}
	perm := &permissionsStub{allow: allow}
	recorder := get(t, testEngine(t, store, perm), "/anomalies?device_ids="+strings.Join(ids, ","), testToken)
	if recorder.Code != http.StatusOK {
		t.Fatalf("expected 200, got %v: %v", recorder.Code, recorder.Body.String())
	}
	sizes := []int{}
	for _, batch := range perm.checkedBatches {
		sizes = append(sizes, len(batch))
	}
	if !reflect.DeepEqual(sizes, []int{100, 100, 50}) {
		t.Errorf("expected batches of 100, 100, 50, got %v", sizes)
	}
	filter := store.lastFilter(t)
	if filter.DeviceIds == nil || !reflect.DeepEqual(*filter.DeviceIds, []string{ids[0], ids[249]}) {
		t.Errorf("expected the allowed devices across all batches, got %v", filter.DeviceIds)
	}
}

// TestListAnomaliesFailureInALaterBatchFailsTheRequest guards against answering with the devices
// of the batches that happened to succeed, which would look like a complete result.
func TestListAnomaliesFailureInALaterBatchFailsTheRequest(t *testing.T) {
	ids := make([]string, 150)
	for i := range ids {
		ids[i] = fmt.Sprintf("d%03d", i)
	}
	store := &storeStub{}
	perm := &permissionsStub{
		allow:       map[string]bool{ids[0]: true},
		err:         errors.New("upstream gone"),
		code:        http.StatusInternalServerError,
		failInBatch: 2,
	}
	recorder := get(t, testEngine(t, store, perm), "/anomalies?device_ids="+strings.Join(ids, ","), testToken)
	if recorder.Code != http.StatusInternalServerError {
		t.Errorf("expected 500, got %v", recorder.Code)
	}
	if len(store.calls) != 0 {
		t.Errorf("the store was read although a batch failed: %v", store.calls)
	}
}

// A literal count, for the reason given at TestListAnomaliesRejectsTooManyHandlers.
func TestListAnomaliesRejectsTooManyDeviceIds(t *testing.T) {
	ids := make([]string, 5000)
	for i := range ids {
		ids[i] = fmt.Sprintf("d%05d", i)
	}
	store, perm := &storeStub{}, &permissionsStub{}
	recorder := get(t, testEngine(t, store, perm), "/anomalies?device_ids="+strings.Join(ids, ","), testToken)
	if recorder.Code != http.StatusBadRequest {
		t.Errorf("expected 400, got %v", recorder.Code)
	}
	if len(perm.checkedBatches) != 0 || len(store.calls) != 0 {
		t.Error("an oversized request must be rejected before anything downstream is asked")
	}
}

func TestListAnomaliesQueryParameters(t *testing.T) {
	from, to := int64(100), int64(200)
	cases := map[string]struct {
		target        string
		expectCode    int
		expectFilter  anomalystore.AnomalyFilter
		expectListed  bool
		expectChecked []string
	}{
		"defaults": {
			target:       "/anomalies",
			expectCode:   http.StatusOK,
			expectFilter: anomalystore.AnomalyFilter{Limit: defaultLimit},
			expectListed: true,
		},
		"an empty device_ids falls back to every readable device": {
			target:       "/anomalies?device_ids=",
			expectCode:   http.StatusOK,
			expectFilter: anomalystore.AnomalyFilter{Limit: defaultLimit},
			expectListed: true,
		},
		"blank entries are dropped and duplicates collapse": {
			target:        "/anomalies?device_ids=d1,,%20d1%20,d2",
			expectCode:    http.StatusOK,
			expectFilter:  anomalystore.AnomalyFilter{Limit: defaultLimit},
			expectChecked: []string{"d1", "d2"},
		},
		"device_ids may also be repeated": {
			target:        "/anomalies?device_ids=d1&device_ids=d2",
			expectCode:    http.StatusOK,
			expectFilter:  anomalystore.AnomalyFilter{Limit: defaultLimit},
			expectChecked: []string{"d1", "d2"},
		},
		"handlers": {
			target:       "/anomalies?handlers=big_jump,%20jump_back",
			expectCode:   http.StatusOK,
			expectFilter: anomalystore.AnomalyFilter{Limit: defaultLimit, Handlers: []string{"big_jump", "jump_back"}},
			expectListed: true,
		},
		"time range": {
			target:       "/anomalies?from=100&to=200",
			expectCode:   http.StatusOK,
			expectFilter: anomalystore.AnomalyFilter{Limit: defaultLimit, From: &from, To: &to},
			expectListed: true,
		},
		"negative timestamps are allowed": {
			target:       "/anomalies?from=-1",
			expectCode:   http.StatusOK,
			expectFilter: anomalystore.AnomalyFilter{Limit: defaultLimit, From: ptr(int64(-1))},
			expectListed: true,
		},
		"limit and offset": {
			target:       "/anomalies?limit=5&offset=10",
			expectCode:   http.StatusOK,
			expectFilter: anomalystore.AnomalyFilter{Limit: 5, Offset: 10},
			expectListed: true,
		},
		"the highest limit": {
			target:       "/anomalies?limit=1000",
			expectCode:   http.StatusOK,
			expectFilter: anomalystore.AnomalyFilter{Limit: maxLimit},
			expectListed: true,
		},
		"limit above the maximum":   {target: "/anomalies?limit=1001", expectCode: http.StatusBadRequest},
		"limit zero":                {target: "/anomalies?limit=0", expectCode: http.StatusBadRequest},
		"negative limit":            {target: "/anomalies?limit=-1", expectCode: http.StatusBadRequest},
		"limit is not a number":     {target: "/anomalies?limit=many", expectCode: http.StatusBadRequest},
		"limit overflows int64":     {target: "/anomalies?limit=9223372036854775808", expectCode: http.StatusBadRequest},
		"negative offset":           {target: "/anomalies?offset=-1", expectCode: http.StatusBadRequest},
		"offset is not a number":    {target: "/anomalies?offset=x", expectCode: http.StatusBadRequest},
		"from is not a number":      {target: "/anomalies?from=yesterday", expectCode: http.StatusBadRequest},
		"to overflows int64":        {target: "/anomalies?to=9223372036854775808", expectCode: http.StatusBadRequest},
		"from is a floating number": {target: "/anomalies?from=1.5", expectCode: http.StatusBadRequest},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			store := &storeStub{result: []anomalystore.Anomaly{}}
			perm := &permissionsStub{accessible: []string{}, allow: map[string]bool{}}
			recorder := get(t, testEngine(t, store, perm), c.target, testToken)
			if recorder.Code != c.expectCode {
				t.Fatalf("expected %v, got %v: %v", c.expectCode, recorder.Code, recorder.Body.String())
			}
			if c.expectCode != http.StatusOK {
				if len(store.calls) != 0 {
					t.Errorf("the store was read for a rejected request: %v", store.calls)
				}
				return
			}
			filter := store.lastFilter(t)
			if filter.DeviceIds == nil {
				t.Fatal("the device restriction was not set")
			}
			// compared separately, it is the authorization result rather than a query parameter
			filter.DeviceIds = nil
			if !reflect.DeepEqual(filter, c.expectFilter) {
				t.Errorf("expected %#v, got %#v", c.expectFilter, filter)
			}
			if c.expectListed && perm.listCalls != 1 {
				t.Errorf("expected one list call, got %v", perm.listCalls)
			}
			if c.expectChecked != nil {
				if len(perm.checkedBatches) != 1 || !reflect.DeepEqual(perm.checkedBatches[0], c.expectChecked) {
					t.Errorf("expected the check %v, got %v", c.expectChecked, perm.checkedBatches)
				}
			}
		})
	}
}

func TestListAnomaliesStoreErrorIsNotLeaked(t *testing.T) {
	store := &storeStub{failErr: errors.New("mongodb://user:secret@mongo:27017 refused")}
	perm := &permissionsStub{accessible: []string{"d1"}}
	recorder := get(t, testEngine(t, store, perm), "/anomalies", testToken)
	if recorder.Code != http.StatusInternalServerError {
		t.Errorf("expected 500, got %v", recorder.Code)
	}
	if strings.Contains(recorder.Body.String(), "secret") {
		t.Errorf("the response leaks the store error: %v", recorder.Body.String())
	}
}

func TestListAnomaliesAnswersWithAnEmptyListRatherThanNull(t *testing.T) {
	store := &storeStub{result: nil, total: 0}
	perm := &permissionsStub{accessible: []string{"d1"}}
	recorder := get(t, testEngine(t, store, perm), "/anomalies", testToken)
	if recorder.Code != http.StatusOK {
		t.Fatalf("expected 200, got %v", recorder.Code)
	}
	if !strings.Contains(recorder.Body.String(), `"anomalies":[]`) {
		t.Errorf("expected an empty list, got %v", recorder.Body.String())
	}
}

func ptr[T any](v T) *T {
	return &v
}

// The count is a literal and not maxRequestedHandlers+1: a test that scales with the bound it
// guards passes no matter how far the bound is raised.
func TestListAnomaliesRejectsTooManyHandlers(t *testing.T) {
	handlers := make([]string, 5000)
	for i := range handlers {
		handlers[i] = fmt.Sprintf("h%05d", i)
	}
	store, perm := &storeStub{}, &permissionsStub{}
	recorder := get(t, testEngine(t, store, perm), "/anomalies?handlers="+strings.Join(handlers, ","), testToken)
	if recorder.Code != http.StatusBadRequest {
		t.Errorf("expected 400, got %v", recorder.Code)
	}
	if len(perm.checkedBatches) != 0 || len(store.calls) != 0 {
		t.Error("an oversized request must be rejected before anything downstream is asked")
	}
}

// A request URI may carry about a million characters, so a parameter can hold far more ids than
// the bound allows. Rejecting it has to cost no more than reading it: an anonymous caller must
// not be able to buy minutes of CPU with one request.
func TestListAnomaliesRejectsAnOversizedListCheaply(t *testing.T) {
	ids := make([]string, 150000)
	for i := range ids {
		ids[i] = fmt.Sprintf("urn:infai:ses:device:%06d", i)
	}
	target := "/anomalies?device_ids=" + strings.Join(ids, ",")
	store, perm := &storeStub{}, &permissionsStub{}
	engine := testEngine(t, store, perm)

	start := time.Now()
	recorder := get(t, engine, target, "")
	withoutToken := time.Since(start)
	if recorder.Code != http.StatusUnauthorized {
		t.Errorf("expected 401 without a token, got %v", recorder.Code)
	}

	start = time.Now()
	recorder = get(t, engine, target, testToken)
	withToken := time.Since(start)
	if recorder.Code != http.StatusBadRequest {
		t.Errorf("expected 400 with a token, got %v", recorder.Code)
	}
	if len(perm.checkedBatches) != 0 || perm.listCalls != 0 || len(store.calls) != 0 {
		t.Error("an oversized request must be rejected before anything downstream is asked")
	}
	// Deduplicating 150000 ids by scanning the result for each one takes about a minute, so the
	// bound is generous enough not to flake and still far below a quadratic scan.
	if withoutToken > 5*time.Second || withToken > 5*time.Second {
		t.Errorf("rejecting 150000 ids took %v without and %v with a token", withoutToken, withToken)
	}
}

func TestListAnomaliesChecksTheTokenBeforeTheQuery(t *testing.T) {
	store, perm := &storeStub{}, &permissionsStub{}
	recorder := get(t, testEngine(t, store, perm), "/anomalies?limit=not-a-number", "")
	if recorder.Code != http.StatusUnauthorized {
		t.Errorf("expected 401 for a broken query without a token, got %v", recorder.Code)
	}
}
