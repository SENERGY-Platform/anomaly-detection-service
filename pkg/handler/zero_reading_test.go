/*
 * Copyright 2025 InfAI (CC SES)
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

package handler

import "strings"

import "testing"

func TestZeroReadingHandler_Handle(t *testing.T) {
	tests := []struct {
		name            string
		values          []interface{}
		wantAnomaly     bool
		wantDescription string
	}{
		{"single_zero_measurement", []interface{}{0.0}, false, ""},
		{"no_measurement", []interface{}{}, false, ""},
		{"all_zero", []interface{}{0.0, 0.0, 0.0, 0.0}, true, zeroReadingDescription},
		{"two_zero", []interface{}{0.0, 0.0}, true, zeroReadingDescription},
		{"zeros_with_increase_at_end", []interface{}{0.0, 0.0, 0.0, 0.001}, false, ""},
		{"increase_at_the_start", []interface{}{0.001, 0.0, 0.0, 0.0}, false, ""},
		{"missing_reading_is_not_zero", []interface{}{nil, nil, nil}, false, ""},
		// A frozen counter is an idle meter as often as a broken one, so it is not reported here.
		{"frozen_counter_is_not_reported", []interface{}{1253.8, 1253.8, 1253.8}, false, ""},
		{"two_equal_is_not_reported", []interface{}{7.5, 7.5}, false, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			anomaly, description, err := ZeroReadingHandler{}.Handle(Context{}, tt.values)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if anomaly != tt.wantAnomaly {
				t.Errorf("anomaly = %v, want %v", anomaly, tt.wantAnomaly)
			}
			if description != tt.wantDescription {
				t.Errorf("description = %q, want %q", description, tt.wantDescription)
			}
		})
	}
}

func TestZeroReadingRegistration(t *testing.T) {
	found := 0
	for _, entry := range Registry.List() {
		if strings.HasPrefix(entry.Name, "zero_reading") {
			found++
			if entry.BufferSize != zeroReadingBufferSize || entry.BufferSize < 2 {
				t.Errorf("%s: buffer size %d", entry.Name, entry.BufferSize)
			}
		}
		// The frozen-counter detector was dropped on purpose, see the comment on Handle.
		if strings.HasPrefix(entry.Name, "standstill") {
			t.Errorf("%s: standstill detector is registered again", entry.Name)
		}
	}
	if found != 3 {
		t.Errorf("registered %d zero reading entries, want 3", found)
	}
}
