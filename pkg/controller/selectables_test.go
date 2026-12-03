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

package controller

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/SENERGY-Platform/anomaly-detection-service/pkg/configuration"
	"github.com/SENERGY-Platform/anomaly-detection-service/pkg/handler"
	"github.com/SENERGY-Platform/device-selection/v2/pkg/client"
	deviceselectionmodel "github.com/SENERGY-Platform/device-selection/v2/pkg/model"
	"github.com/SENERGY-Platform/models/go/models"
)

const functionId = models.URN_PREFIX + "measuring-function:f"

func testSelectable(deviceId string, serviceIds ...string) deviceselectionmodel.Selectable {
	result := deviceselectionmodel.Selectable{
		Device: &deviceselectionmodel.PermSearchDevice{Device: models.Device{Id: deviceId}},
	}
	for _, serviceId := range serviceIds {
		result.Services = append(result.Services, models.Service{Id: serviceId})
	}
	return result
}

// selectableIds flattens a merge result so a failure prints the devices and services instead
// of nested structs
func selectableIds(selectables []deviceselectionmodel.Selectable) map[string][]string {
	result := map[string][]string{}
	for _, selectable := range selectables {
		deviceId := ""
		if selectable.Device != nil {
			deviceId = selectable.Device.Id
		}
		serviceIds := []string{}
		for _, service := range selectable.Services {
			serviceIds = append(serviceIds, service.Id)
		}
		result[deviceId] = serviceIds
	}
	return result
}

func TestMergeSelectables(t *testing.T) {
	tests := []struct {
		name     string
		into     []deviceselectionmodel.Selectable
		add      []deviceselectionmodel.Selectable
		expected map[string][]string
	}{
		{
			name:     "a device found through two aspects collapses into one entry",
			into:     []deviceselectionmodel.Selectable{testSelectable("d1", "s1")},
			add:      []deviceselectionmodel.Selectable{testSelectable("d1", "s2")},
			expected: map[string][]string{"d1": {"s1", "s2"}},
		},
		{
			name:     "a service matching through both aspects is kept once",
			into:     []deviceselectionmodel.Selectable{testSelectable("d1", "s1")},
			add:      []deviceselectionmodel.Selectable{testSelectable("d1", "s1", "s2")},
			expected: map[string][]string{"d1": {"s1", "s2"}},
		},
		{
			name:     "two different devices both survive",
			into:     []deviceselectionmodel.Selectable{testSelectable("d1", "s1")},
			add:      []deviceselectionmodel.Selectable{testSelectable("d2", "s2")},
			expected: map[string][]string{"d1": {"s1"}, "d2": {"s2"}},
		},
		{
			name: "an entry without a device is skipped",
			into: []deviceselectionmodel.Selectable{testSelectable("d1", "s1")},
			add: []deviceselectionmodel.Selectable{
				{Services: []models.Service{{Id: "s9"}}},
				testSelectable("d2", "s2"),
			},
			expected: map[string][]string{"d1": {"s1"}, "d2": {"s2"}},
		},
		{
			name:     "an empty addition changes nothing",
			into:     []deviceselectionmodel.Selectable{testSelectable("d1", "s1")},
			add:      nil,
			expected: map[string][]string{"d1": {"s1"}},
		},
		{
			name:     "the first addition is the whole result",
			into:     nil,
			add:      []deviceselectionmodel.Selectable{testSelectable("d1", "s1")},
			expected: map[string][]string{"d1": {"s1"}},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			actual := selectableIds(mergeSelectables(test.into, test.add))
			if !reflect.DeepEqual(actual, test.expected) {
				t.Errorf("unexpected merge result\ne=%#v\na=%#v\n", test.expected, actual)
			}
		})
	}
}

// TestMergeSelectablesDoesNotWriteIntoTheInput pins that an adopted entry owns its services.
// The entry is copied by value, so without a copy of the slice the union of a later aspect
// would be written into the spare capacity of the slice the caller still holds.
func TestMergeSelectablesDoesNotWriteIntoTheInput(t *testing.T) {
	shared := make([]models.Service, 1, 2)
	shared[0] = models.Service{Id: "s1"}
	first := []deviceselectionmodel.Selectable{{
		Device:   &deviceselectionmodel.PermSearchDevice{Device: models.Device{Id: "d1"}},
		Services: shared,
	}}

	merged := mergeSelectables(nil, first)
	merged = mergeSelectables(merged, []deviceselectionmodel.Selectable{testSelectable("d1", "s2")})

	if actual := selectableIds(merged); !reflect.DeepEqual(actual, map[string][]string{"d1": {"s1", "s2"}}) {
		t.Errorf("unexpected merge result %#v", actual)
	}
	if spare := shared[:cap(shared)]; spare[1].Id != "" {
		t.Errorf("merge wrote %v into the spare capacity of the input", spare[1].Id)
	}
}

// selectionClientStub answers GetSelectables from a table by aspect id and records what it was
// asked. The embedded interface is nil on purpose: any other call panics rather than returning
// a zero value.
type selectionClientStub struct {
	client.Client
	byAspect  map[string][]deviceselectionmodel.Selectable
	requested [][]string
	err       error
}

func (this *selectionClientStub) GetSelectables(_ context.Context, _ string, criteria []models.DeviceGroupFilterCriteria, _ *client.GetSelectablesOptions) ([]deviceselectionmodel.Selectable, int, error) {
	aspectIds := []string{}
	for _, c := range criteria {
		aspectIds = append(aspectIds, c.AspectIds...)
	}
	this.requested = append(this.requested, aspectIds)
	if this.err != nil {
		return nil, 500, this.err
	}
	result := []deviceselectionmodel.Selectable{}
	for _, aspectId := range aspectIds {
		result = append(result, this.byAspect[aspectId]...)
	}
	return result, 200, nil
}

func newSelectionTestController(selectionClient client.Client) *Controller {
	return &Controller{
		config:          configuration.Config{},
		selectionClient: selectionClient,
	}
}

func newSelectionClientStub() *selectionClientStub {
	return &selectionClientStub{
		byAspect: map[string][]deviceselectionmodel.Selectable{
			aspectA: {testSelectable("d1", "s1"), testSelectable("d2", "s2")},
			aspectB: {testSelectable("d1", "s3"), testSelectable("d3", "s4")},
		},
	}
}

func TestGetSelectables(t *testing.T) {
	// One request per aspect is the fix itself: the device-selection reads several aspect ids
	// of one criteria as an AND, which no content variable of one aspect class can satisfy.
	t.Run("an any aspect entry is queried once per aspect", func(t *testing.T) {
		stub := newSelectionClientStub()
		entry := handler.Entry{Name: "any", Function: functionId, Aspects: []string{aspectA, aspectB}, MatchAnyAspect: true}
		selectables, err := newSelectionTestController(stub).getSelectables(entry)
		if err != nil {
			t.Error(err)
			return
		}
		expectedRequests := [][]string{{aspectA}, {aspectB}}
		if !reflect.DeepEqual(stub.requested, expectedRequests) {
			t.Errorf("unexpected requests\ne=%#v\na=%#v\n", expectedRequests, stub.requested)
		}
		expected := map[string][]string{"d1": {"s1", "s3"}, "d2": {"s2"}, "d3": {"s4"}}
		if actual := selectableIds(selectables); !reflect.DeepEqual(actual, expected) {
			t.Errorf("unexpected selectables\ne=%#v\na=%#v\n", expected, actual)
		}
	})

	t.Run("an and set entry stays one request", func(t *testing.T) {
		stub := newSelectionClientStub()
		entry := handler.Entry{Name: "and", Function: functionId, Aspects: []string{aspectA, aspectB}}
		_, err := newSelectionTestController(stub).getSelectables(entry)
		if err != nil {
			t.Error(err)
			return
		}
		expectedRequests := [][]string{{aspectA, aspectB}}
		if !reflect.DeepEqual(stub.requested, expectedRequests) {
			t.Errorf("unexpected requests\ne=%#v\na=%#v\n", expectedRequests, stub.requested)
		}
	})

	// A partial result would leave the handler running on some of its devices without anyone
	// noticing, so the first failing aspect aborts the whole registration.
	t.Run("an error of one aspect aborts", func(t *testing.T) {
		stub := newSelectionClientStub()
		stub.err = errors.New("nope")
		entry := handler.Entry{Name: "any", Function: functionId, Aspects: []string{aspectA, aspectB}, MatchAnyAspect: true}
		selectables, err := newSelectionTestController(stub).getSelectables(entry)
		if !errors.Is(err, stub.err) {
			t.Errorf("expected the selection error, got %#v", err)
		}
		if selectables != nil {
			t.Errorf("expected no selectables, got %#v", selectables)
		}
		if len(stub.requested) != 1 {
			t.Errorf("expected the first error to abort, got %#v", stub.requested)
		}
	})
}
