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
	"strings"
	"testing"

	"github.com/SENERGY-Platform/anomaly-detection-service/pkg/configuration"
	"github.com/SENERGY-Platform/anomaly-detection-service/pkg/handler"
	marshallerconfig "github.com/SENERGY-Platform/marshaller/lib/config"
	marshaller "github.com/SENERGY-Platform/marshaller/lib/marshaller/v2"
	"github.com/SENERGY-Platform/models/go/models"
)

const (
	getEnergy         = "urn:infai:ses:measuring-function:474471c3-e401-4b54-8963-53739a3b1de4"
	aspectTotal       = "urn:infai:ses:aspect:fdc999eb-d366-44e8-9d24-bfd48d5fece1"
	aspectConsumption = "urn:infai:ses:aspect:74a7b913-73ac-42b7-9b35-573f2c1e97cf"
	aspectElectricity = "urn:infai:ses:aspect:412a48ad-3a80-46f7-8b99-408c4b9c3528"
	aspectHeating     = "urn:infai:ses:aspect:1d69d3b6-d16f-430c-bf58-f23b26cd84c4"
	aspectGeneration  = "urn:infai:ses:aspect:fa09fdeb-3dbe-42ca-9404-1ee9380bce2f"
	aspectToday       = "urn:infai:ses:aspect:82b9e844-1fa6-4fb5-8213-ec7333a9a8ba"
	aspectNet         = "urn:infai:ses:aspect:9f2c8ddf-47e9-42a0-9278-68ca21668abd"

	consumptionEntry = "jump_back_anom_electricity_consumption_total_kwh"
	generationEntry  = "jump_back_anom_electricity_generation_kwh"
)

// energyAspectRepo holds the energy aspects as the platform has them: each one a root without
// children, so a variable matches only through the aspects it lists itself.
func energyAspectRepo() *aspectNodeRepo {
	repo := &aspectNodeRepo{nodes: map[string]models.AspectNode{}}
	for name, id := range map[string]string{
		"Total": aspectTotal, "Consumption": aspectConsumption, "Electricity": aspectElectricity,
		"Heating": aspectHeating, "Generation": aspectGeneration, "Today": aspectToday, "Net": aspectNet,
	} {
		repo.nodes[id] = models.AspectNode{Id: id, Name: name, RootId: id}
	}
	return repo
}

// registeredInfo builds the router entry of a registration from handler.Registry, so the test
// pins the aspects the service really registers.
func registeredInfo(t *testing.T, name string) *HandlerInfo {
	t.Helper()
	for _, entry := range handler.Registry.List() {
		if entry.Name == name {
			info, err := newAspectTestController(energyAspectRepo()).createRouterEntry(entry, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			info.config = configuration.Config{}
			info.marshaller = marshaller.New(marshallerconfig.Config{}, nil, nil)
			return &info
		}
	}
	t.Fatalf("%v is not registered", name)
	return nil
}

type energyLeaf struct {
	name    string
	aspects []string
}

// energyService has one output with a Get Energy leaf per given leaf, in the given order. The
// deprecated AspectId is set to Electricity as the device-repository reports it, so a match on it
// alone would not tell the registers apart.
func energyService(id string, leaves ...energyLeaf) models.Service {
	variables := []models.ContentVariable{}
	for _, leaf := range leaves {
		variables = append(variables, models.ContentVariable{
			Name:       leaf.name,
			FunctionId: getEnergy,
			AspectId:   aspectElectricity,
			AspectIds:  leaf.aspects,
		})
	}
	return models.Service{
		Id:      id,
		Outputs: []models.Content{{ContentVariable: models.ContentVariable{Name: "meter", SubContentVariables: variables}}},
	}
}

var (
	import180 = energyLeaf{name: "obis_1_8_0", aspects: []string{aspectElectricity, aspectConsumption}}
	export280 = energyLeaf{name: "obis_2_8_0", aspects: []string{aspectElectricity, aspectGeneration}}
)

// TestOutputPathFeedIn pins which register each registration reads. The Generation registration
// must never read the consumption register, and adding it must not move the existing
// registration off the register it read before.
func TestOutputPathFeedIn(t *testing.T) {
	tests := []struct {
		name                string
		service             models.Service
		expectedConsumption string // empty: no path
		expectedGeneration  string
	}{
		{
			name:                "one service, import declared first",
			service:             energyService("s", import180, export280),
			expectedConsumption: "meter.obis_1_8_0",
			expectedGeneration:  "meter.obis_2_8_0",
		},
		{
			name:                "one service, export declared first",
			service:             energyService("s", export280, import180),
			expectedConsumption: "meter.obis_1_8_0",
			expectedGeneration:  "meter.obis_2_8_0",
		},
		{
			name: "one service, import also carries Total",
			service: energyService("s",
				energyLeaf{name: "energy", aspects: []string{aspectElectricity, aspectConsumption, aspectTotal}},
				energyLeaf{name: "en_out", aspects: []string{aspectElectricity, aspectNet, aspectGeneration}}),
			expectedConsumption: "meter.energy",
			expectedGeneration:  "meter.en_out",
		},
		{
			name:                "import-only service",
			service:             energyService("s", import180),
			expectedConsumption: "meter.obis_1_8_0",
			expectedGeneration:  "",
		},
		// A service of its own for the export register is matched by the existing registration
		// through Electricity. That predates the Generation registration and is pinned so a
		// change to it is a decision rather than an accident.
		{
			name:                "export-only service",
			service:             energyService("s", export280),
			expectedConsumption: "meter.obis_2_8_0",
			expectedGeneration:  "meter.obis_2_8_0",
		},
		// An inverter lists a daily counter before the total, both with Generation. The daily
		// counter resets at midnight, which jump_back would report every night.
		{
			name: "daily counter only",
			service: energyService("s",
				energyLeaf{name: "production_today", aspects: []string{aspectElectricity, aspectToday, aspectGeneration}}),
			expectedConsumption: "meter.production_today",
			expectedGeneration:  "",
		},
		{
			name: "daily counter declared before a counter without Total",
			service: energyService("s",
				energyLeaf{name: "production_today", aspects: []string{aspectElectricity, aspectToday, aspectGeneration}},
				energyLeaf{name: "obis_2_8_0", aspects: []string{aspectElectricity, aspectGeneration}}),
			expectedConsumption: "meter.production_today",
			expectedGeneration:  "meter.obis_2_8_0",
		},
		{
			name: "daily counter declared before the total",
			service: energyService("s",
				energyLeaf{name: "production_today", aspects: []string{aspectElectricity, aspectToday, aspectGeneration}},
				energyLeaf{name: "production_total", aspects: []string{aspectElectricity, aspectGeneration, aspectTotal}}),
			expectedConsumption: "meter.production_total",
			expectedGeneration:  "meter.production_total",
		},
	}
	consumption := registeredInfo(t, consumptionEntry)
	generation := registeredInfo(t, generationEntry)
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			for _, c := range []struct {
				info     *HandlerInfo
				expected string
			}{{consumption, test.expectedConsumption}, {generation, test.expectedGeneration}} {
				path, err := c.info.outputPath(test.service)
				if c.expected == "" {
					if err == nil {
						t.Errorf("%v: expected no path, got %q", c.info.handler.Name, path)
					}
					continue
				}
				if err != nil || path != c.expected {
					t.Errorf("%v: expected %q, got %q err=%v", c.info.handler.Name, c.expected, path, err)
				}
			}
		})
	}
}

// The feed-in registrations keep the prefixes the stored buffers and the downstream report rely
// on, zero_reading is left out on purpose, and the consumption registrations keep their names.
func TestFeedInRegistrations(t *testing.T) {
	registered := map[string]handler.Entry{}
	for _, entry := range handler.Registry.List() {
		registered[entry.Name] = entry
	}
	for _, name := range []string{
		"zero_reading_anom_electricity_consumption_total_kwh",
		"jump_back_anom_electricity_consumption_total_kwh",
		"big_jump_anom_electricity_consumption_total_kwh",
	} {
		if _, ok := registered[name]; !ok {
			t.Errorf("existing registration %v is missing", name)
		}
	}
	for _, name := range []string{"jump_back_anom_electricity_generation_kwh", "big_jump_anom_electricity_generation_kwh"} {
		entry, ok := registered[name]
		if !ok {
			t.Errorf("%v is not registered", name)
			continue
		}
		if entry.MatchAnyAspect || len(entry.GetAspects()) != 1 || entry.GetAspects()[0] != aspectGeneration {
			t.Errorf("%v: expected Generation as the only aspect, got %#v any=%v", name, entry.GetAspects(), entry.MatchAnyAspect)
		}
		if len(entry.PreferAspects) != 1 || entry.PreferAspects[0] != aspectTotal {
			t.Errorf("%v: expected Total as the preferred aspect, got %#v", name, entry.PreferAspects)
		}
		if len(entry.AvoidAspects) != 1 || entry.AvoidAspects[0] != aspectToday {
			t.Errorf("%v: expected Today as the avoided aspect, got %#v", name, entry.AvoidAspects)
		}
		if entry.Function != getEnergy {
			t.Errorf("%v: unexpected function %v", name, entry.Function)
		}
	}
	for name := range registered {
		if strings.HasPrefix(name, "zero_reading_") && strings.Contains(name, "generation") {
			t.Errorf("zero_reading must not be registered for the feed-in register, found %v", name)
		}
	}
}
