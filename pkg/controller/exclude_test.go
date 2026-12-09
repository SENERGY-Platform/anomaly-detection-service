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
	"reflect"
	"testing"

	"github.com/SENERGY-Platform/anomaly-detection-service/pkg/configuration"
	"github.com/SENERGY-Platform/anomaly-detection-service/pkg/handler"
	deviceselectionmodel "github.com/SENERGY-Platform/device-selection/v2/pkg/model"
	"github.com/SENERGY-Platform/models/go/models"
)

const testDetectorAttribute = "anomaly-detector"

// attributedSelectable is a device selected for the detector with the given extra attributes.
func attributedSelectable(deviceId string, attributes map[string]string, serviceIds ...string) deviceselectionmodel.Selectable {
	result := testSelectable(deviceId, serviceIds...)
	result.Device.Attributes = []models.Attribute{{Key: testDetectorAttribute, Value: "true"}}
	for key, value := range attributes {
		result.Device.Attributes = append(result.Device.Attributes, models.Attribute{Key: key, Value: value})
	}
	return result
}

func TestExcludesDetector(t *testing.T) {
	ctrl := &Controller{config: configuration.Config{AnomalyDetectorAttribute: testDetectorAttribute}}
	tests := []struct {
		name     string
		value    *string
		detector string
		expected bool
	}{
		{name: "no attribute", value: nil, detector: "zero_reading_a", expected: false},
		{name: "exact name", value: ptr("zero_reading_a"), detector: "zero_reading_a", expected: true},
		{name: "one of several, whitespace trimmed", value: ptr(" jump_back_a , zero_reading_a "), detector: "zero_reading_a", expected: true},
		{name: "other detector of the list stays", value: ptr("zero_reading_a"), detector: "jump_back_a", expected: false},
		{name: "prefix is not a name", value: ptr("zero_reading"), detector: "zero_reading_a", expected: false},
		{name: "longer name is not a match", value: ptr("zero_reading_a_b"), detector: "zero_reading_a", expected: false},
		{name: "case matters", value: ptr("Zero_Reading_A"), detector: "zero_reading_a", expected: false},
		{name: "empty value", value: ptr(""), detector: "zero_reading_a", expected: false},
		{name: "empty entries are skipped", value: ptr(",,zero_reading_a,"), detector: "zero_reading_a", expected: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			attributes := map[string]string{}
			if test.value != nil {
				attributes[testDetectorAttribute+"/exclude"] = *test.value
			}
			device := attributedSelectable("d", attributes).Device
			if actual := ctrl.excludesDetector(device, test.detector); actual != test.expected {
				t.Errorf("expected %v, got %v", test.expected, actual)
			}
		})
	}
	t.Run("other attribute key is ignored", func(t *testing.T) {
		device := attributedSelectable("d", map[string]string{"exclude": "zero_reading_a"}).Device
		if ctrl.excludesDetector(device, "zero_reading_a") {
			t.Error("expected only the prefixed key to count")
		}
	})
	t.Run("nil device", func(t *testing.T) {
		if ctrl.excludesDetector(nil, "zero_reading_a") {
			t.Error("expected false for a nil device")
		}
	})
}

func ptr[T any](value T) *T {
	return &value
}

// protocolRepo adds the protocol listing LoadRegister starts with to the aspect node stub.
type protocolRepo struct {
	*aspectNodeRepo
}

func (this protocolRepo) ListProtocols(_ string, _ int64, _ int64, _ string) ([]models.Protocol, error, int) {
	return nil, nil, 200
}

type noopHandler struct{}

func (noopHandler) Handle(_ handler.Context, _ []interface{}) (bool, string, error) {
	return false, "", nil
}

// An excluded detector drops the device from that handler only, and its topic is still consumed.
func TestLoadRegisterHonoursExclude(t *testing.T) {
	stub := &selectionClientStub{byAspect: map[string][]deviceselectionmodel.Selectable{
		aspectA: {
			attributedSelectable("d1", map[string]string{testDetectorAttribute + "/exclude": "first"}, "s1"),
			attributedSelectable("d2", nil, "s2"),
		},
	}}
	ctrl := &Controller{
		config:           configuration.Config{AnomalyDetectorAttribute: testDetectorAttribute},
		selectionClient:  stub,
		deviceRepoClient: protocolRepo{newAspectNodeRepo()},
	}
	register := handler.NewRegister()
	register.RegisterWithAspects("first", "", functionId, []string{aspectA}, "", 1, noopHandler{})
	register.RegisterWithAspects("second", "", functionId, []string{aspectA}, "", 1, noopHandler{})

	serviceIds, err := ctrl.LoadRegister(register)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(serviceIds, []string{"s1", "s2"}) {
		t.Errorf("expected both services consumed, got %#v", serviceIds)
	}
	matches := map[string]map[string][]string{}
	for _, info := range ctrl.handler {
		matches[info.handler.Name] = selectableIds(info.match)
	}
	expected := map[string]map[string][]string{
		"first":  {"d2": {"s2"}},
		"second": {"d1": {"s1"}, "d2": {"s2"}},
	}
	if !reflect.DeepEqual(matches, expected) {
		t.Errorf("unexpected matches\ne=%#v\na=%#v\n", expected, matches)
	}
}
