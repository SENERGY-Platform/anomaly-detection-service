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

package handler

import (
	"reflect"
	"testing"
)

type noopHandler struct{}

func (this noopHandler) Handle(_ Context, _ []interface{}) (anomaly bool, description string, err error) {
	return false, "", nil
}

// TestEntryGetAspects covers the alias: whatever a registration named, the aspects a reader
// of the entry gets are the same list.
func TestEntryGetAspects(t *testing.T) {
	tests := []struct {
		name     string
		entry    Entry
		expected []string
	}{
		{
			name:     "deprecated single aspect",
			entry:    Entry{Aspect: "urn:infai:ses:aspect:a"},
			expected: []string{"urn:infai:ses:aspect:a"},
		},
		{
			name:     "list with one element",
			entry:    Entry{Aspects: []string{"urn:infai:ses:aspect:a"}},
			expected: []string{"urn:infai:ses:aspect:a"},
		},
		{
			name:     "list with two elements",
			entry:    Entry{Aspects: []string{"urn:infai:ses:aspect:a", "urn:infai:ses:aspect:b"}},
			expected: []string{"urn:infai:ses:aspect:a", "urn:infai:ses:aspect:b"},
		},
		{
			name:     "no aspect at all is no filter",
			entry:    Entry{},
			expected: nil,
		},
		{
			name: "deprecated field is appended to the list",
			entry: Entry{
				Aspect:  "urn:infai:ses:aspect:b",
				Aspects: []string{"urn:infai:ses:aspect:a"},
			},
			expected: []string{"urn:infai:ses:aspect:a", "urn:infai:ses:aspect:b"},
		},
		{
			name: "deprecated field already in the list is not duplicated",
			entry: Entry{
				Aspect:  "urn:infai:ses:aspect:a",
				Aspects: []string{"urn:infai:ses:aspect:a", "urn:infai:ses:aspect:b"},
			},
			expected: []string{"urn:infai:ses:aspect:a", "urn:infai:ses:aspect:b"},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			actual := test.entry.GetAspects()
			if !reflect.DeepEqual(actual, test.expected) {
				t.Errorf("unexpected aspects\ne=%#v\na=%#v\n", test.expected, actual)
			}
		})
	}
}

// TestRegisterIsAliasForSingleElementList is the compatibility guarantee: a handler
// registered the old way and one registered with a one element list are indistinguishable
// to everything that reads the register.
func TestRegisterIsAliasForSingleElementList(t *testing.T) {
	aspectId := "urn:infai:ses:aspect:a"
	functionId := "urn:infai:ses:measuring-function:f"
	characteristicId := "urn:infai:ses:characteristic:c"

	reg := NewRegister()
	reg.Register("deprecated", "Display", functionId, aspectId, characteristicId, 5, noopHandler{})
	reg.RegisterWithAspects("list", "Display", functionId, []string{aspectId}, characteristicId, 5, noopHandler{})

	entries := map[string]Entry{}
	for _, entry := range reg.List() {
		entries[entry.Name] = entry
	}
	if len(entries) != 2 {
		t.Errorf("expected 2 entries, got %v", len(entries))
		return
	}

	expected := []string{aspectId}
	for name, entry := range entries {
		actual := entry.GetAspects()
		if !reflect.DeepEqual(actual, expected) {
			t.Errorf("unexpected aspects for %v\ne=%#v\na=%#v\n", name, expected, actual)
		}
		if entry.Function != functionId {
			t.Errorf("unexpected function for %v: %v", name, entry.Function)
		}
		if entry.Characteristic != characteristicId {
			t.Errorf("unexpected characteristic for %v: %v", name, entry.Characteristic)
		}
		if entry.BufferSize != 5 {
			t.Errorf("unexpected buffer size for %v: %v", name, entry.BufferSize)
		}
	}
}

func TestRegisterWithAspectsStoresTheList(t *testing.T) {
	aspectIds := []string{"urn:infai:ses:aspect:a", "urn:infai:ses:aspect:b"}

	reg := NewRegister()
	reg.RegisterWithAspects("test", "Display", "urn:infai:ses:measuring-function:f", aspectIds, "urn:infai:ses:characteristic:c", 2, noopHandler{})

	list := reg.List()
	if len(list) != 1 {
		t.Errorf("expected 1 entry, got %v", len(list))
		return
	}
	if !reflect.DeepEqual(list[0].GetAspects(), aspectIds) {
		t.Errorf("unexpected aspects\ne=%#v\na=%#v\n", aspectIds, list[0].GetAspects())
	}
}

// TestRegisterWithAspectsIgnoresEmptyBuffer keeps the skip rule of the deprecated Register on
// the new one: a handler that never gets values is not stored.
func TestRegisterWithAspectsIgnoresEmptyBuffer(t *testing.T) {
	reg := NewRegister()
	reg.RegisterWithAspects("test", "Display", "urn:infai:ses:measuring-function:f", []string{"urn:infai:ses:aspect:a"}, "urn:infai:ses:characteristic:c", 0, noopHandler{})
	if len(reg.List()) != 0 {
		t.Errorf("expected no entry, got %#v", reg.List())
	}
}

// TestRegisterAspectMatchMode pins which registration makes the aspects a choice.
// GetAspects answers the same either way, so the flag is the only thing that tells a handler
// matching any of its aspects apart from one needing all of them.
func TestRegisterAspectMatchMode(t *testing.T) {
	aspectIds := []string{"urn:infai:ses:aspect:a", "urn:infai:ses:aspect:b"}
	functionId := "urn:infai:ses:measuring-function:f"
	characteristicId := "urn:infai:ses:characteristic:c"

	tests := []struct {
		name            string
		register        func(reg *Register)
		expectedAspects []string
		expectedAny     bool
	}{
		{
			name: "deprecated single aspect is not a choice",
			register: func(reg *Register) {
				reg.Register("test", "Display", functionId, aspectIds[0], characteristicId, 2, noopHandler{})
			},
			expectedAspects: []string{aspectIds[0]},
			expectedAny:     false,
		},
		{
			name: "aspect list is not a choice",
			register: func(reg *Register) {
				reg.RegisterWithAspects("test", "Display", functionId, aspectIds, characteristicId, 2, noopHandler{})
			},
			expectedAspects: aspectIds,
			expectedAny:     false,
		},
		{
			name: "any aspect list is a choice",
			register: func(reg *Register) {
				reg.RegisterWithAnyAspect("test", "Display", functionId, aspectIds, characteristicId, 2, noopHandler{})
			},
			expectedAspects: aspectIds,
			expectedAny:     true,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			reg := NewRegister()
			test.register(reg)
			list := reg.List()
			if len(list) != 1 {
				t.Errorf("expected 1 entry, got %v", len(list))
				return
			}
			if !reflect.DeepEqual(list[0].GetAspects(), test.expectedAspects) {
				t.Errorf("unexpected aspects\ne=%#v\na=%#v\n", test.expectedAspects, list[0].GetAspects())
			}
			if list[0].MatchAnyAspect != test.expectedAny {
				t.Errorf("unexpected MatchAnyAspect: %v", list[0].MatchAnyAspect)
			}
			if list[0].Function != functionId {
				t.Errorf("unexpected function: %v", list[0].Function)
			}
			if list[0].Characteristic != characteristicId {
				t.Errorf("unexpected characteristic: %v", list[0].Characteristic)
			}
			if list[0].BufferSize != 2 {
				t.Errorf("unexpected buffer size: %v", list[0].BufferSize)
			}
		})
	}
}

// TestRegisterWithAnyAspectIgnoresEmptyBuffer keeps the skip rule of the other registrations
// on the new one: a handler that never gets values is not stored.
func TestRegisterWithAnyAspectIgnoresEmptyBuffer(t *testing.T) {
	reg := NewRegister()
	reg.RegisterWithAnyAspect("test", "Display", "urn:infai:ses:measuring-function:f", []string{"urn:infai:ses:aspect:a"}, "urn:infai:ses:characteristic:c", 0, noopHandler{})
	if len(reg.List()) != 0 {
		t.Errorf("expected no entry, got %#v", reg.List())
	}
}

// TestRegisterStoresDisplayName pins that every registration method keeps the display name
// apart from the name, which keys stored data.
func TestRegisterStoresDisplayName(t *testing.T) {
	functionId := "urn:infai:ses:measuring-function:f"
	characteristicId := "urn:infai:ses:characteristic:c"
	aspectIds := []string{"urn:infai:ses:aspect:a"}

	tests := []struct {
		name     string
		register func(reg *Register)
	}{
		{"Register", func(reg *Register) {
			reg.Register("key", "Readable", functionId, aspectIds[0], characteristicId, 2, noopHandler{})
		}},
		{"RegisterWithAspects", func(reg *Register) {
			reg.RegisterWithAspects("key", "Readable", functionId, aspectIds, characteristicId, 2, noopHandler{})
		}},
		{"RegisterWithAnyAspect", func(reg *Register) {
			reg.RegisterWithAnyAspect("key", "Readable", functionId, aspectIds, characteristicId, 2, noopHandler{})
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			reg := NewRegister()
			test.register(reg)
			list := reg.List()
			if len(list) != 1 {
				t.Errorf("expected 1 entry, got %v", len(list))
				return
			}
			if list[0].Name != "key" {
				t.Errorf("unexpected name: %v", list[0].Name)
			}
			if list[0].DisplayName != "Readable" {
				t.Errorf("unexpected display name: %v", list[0].DisplayName)
			}
		})
	}
}

func TestEntryGetDisplayName(t *testing.T) {
	tests := []struct {
		name     string
		entry    Entry
		expected string
	}{
		{"display name set", Entry{Name: "key", DisplayName: "Readable"}, "Readable"},
		{"empty display name falls back to the name", Entry{Name: "key"}, "key"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if actual := test.entry.GetDisplayName(); actual != test.expected {
				t.Errorf("unexpected display name\ne=%q\na=%q\n", test.expected, actual)
			}
		})
	}
}

// TestKwhHandlersAspects pins the aspects of the three kWh handlers: the order is the order
// the marshaller tries them in.
func TestKwhHandlersAspects(t *testing.T) {
	expected := []string{
		"urn:infai:ses:aspect:fdc999eb-d366-44e8-9d24-bfd48d5fece1", // Total
		"urn:infai:ses:aspect:74a7b913-73ac-42b7-9b35-573f2c1e97cf", // Consumption
		"urn:infai:ses:aspect:412a48ad-3a80-46f7-8b99-408c4b9c3528", // Electricity
		"urn:infai:ses:aspect:1d69d3b6-d16f-430c-bf58-f23b26cd84c4", // Heating
	}
	names := []string{
		"big_jump_anom_electricity_consumption_total_kwh",
		"jump_back_anom_electricity_consumption_total_kwh",
		"zero_reading_anom_electricity_consumption_total_kwh",
	}
	entries := map[string]Entry{}
	for _, entry := range Registry.List() {
		entries[entry.Name] = entry
	}
	for _, name := range names {
		entry, ok := entries[name]
		if !ok {
			t.Errorf("%v is not registered", name)
			continue
		}
		if !entry.MatchAnyAspect {
			t.Errorf("%v does not match any aspect", name)
		}
		if !reflect.DeepEqual(entry.GetAspects(), expected) {
			t.Errorf("unexpected aspects for %v\ne=%#v\na=%#v\n", name, expected, entry.GetAspects())
		}
	}
}

func TestRegisterWithPreferredAspects(t *testing.T) {
	reg := NewRegister()
	reg.RegisterWithPreferredAspects("test", "Display", "urn:infai:ses:measuring-function:f", []string{"urn:infai:ses:aspect:a"}, []string{"urn:infai:ses:aspect:t"}, []string{"urn:infai:ses:aspect:d"}, "urn:infai:ses:characteristic:c", 2, noopHandler{})
	reg.RegisterWithPreferredAspects("empty", "Display", "urn:infai:ses:measuring-function:f", []string{"urn:infai:ses:aspect:a"}, []string{"urn:infai:ses:aspect:t"}, []string{"urn:infai:ses:aspect:d"}, "urn:infai:ses:characteristic:c", 0, noopHandler{})
	list := reg.List()
	if len(list) != 1 {
		t.Fatalf("expected only the entry with a buffer, got %#v", list)
	}
	entry := list[0]
	if !reflect.DeepEqual(entry.GetAspects(), []string{"urn:infai:ses:aspect:a"}) || !reflect.DeepEqual(entry.PreferAspects, []string{"urn:infai:ses:aspect:t"}) {
		t.Errorf("unexpected aspects %#v, preferred %#v", entry.GetAspects(), entry.PreferAspects)
	}
	if !reflect.DeepEqual(entry.AvoidAspects, []string{"urn:infai:ses:aspect:d"}) {
		t.Errorf("unexpected avoided aspects %#v", entry.AvoidAspects)
	}
	if entry.MatchAnyAspect || entry.BufferSize != 2 {
		t.Errorf("unexpected entry %#v", entry)
	}
}
