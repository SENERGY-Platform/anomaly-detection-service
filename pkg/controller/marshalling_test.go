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

package controller

import (
	"testing"

	"github.com/SENERGY-Platform/anomaly-detection-service/pkg/configuration"
	"github.com/SENERGY-Platform/anomaly-detection-service/pkg/handler"
	marshallerconfig "github.com/SENERGY-Platform/marshaller/lib/config"
	marshaller "github.com/SENERGY-Platform/marshaller/lib/marshaller/v2"
	"github.com/SENERGY-Platform/models/go/models"
)

const marshalTestFunction = models.URN_PREFIX + "measuring-function:f"

// meterService has one output variable that carries the given aspect and the test function.
func meterService(aspectId string) models.Service {
	return models.Service{
		Id: "s",
		Outputs: []models.Content{{
			ContentVariable: models.ContentVariable{
				Name: "root",
				SubContentVariables: []models.ContentVariable{
					{Name: "reading", AspectId: aspectId, FunctionId: marshalTestFunction},
				},
			},
		}},
	}
}

func newMarshalTestInfo(t *testing.T, entry handler.Entry, aspectIds ...string) *HandlerInfo {
	nodes, err := newAspectTestController(newAspectNodeRepo()).getAspectNodes(aspectIds)
	if err != nil {
		t.Fatal(err)
	}
	entry.Function = marshalTestFunction
	return &HandlerInfo{
		config:      configuration.Config{},
		handler:     entry,
		aspectNodes: nodes,
		marshaller:  marshaller.New(marshallerconfig.Config{}, nil, nil),
	}
}

func TestOutputPathAnyAspect(t *testing.T) {
	anyEntry := handler.Entry{Name: "any", Aspects: []string{aspectA, aspectB}, MatchAnyAspect: true}

	t.Run("second aspect alone is enough", func(t *testing.T) {
		path, err := newMarshalTestInfo(t, anyEntry, aspectA, aspectB).outputPath(meterService(aspectB))
		if err != nil || path != "root.reading" {
			t.Errorf("path=%q err=%v", path, err)
		}
	})

	t.Run("first aspect alone is enough", func(t *testing.T) {
		path, err := newMarshalTestInfo(t, anyEntry, aspectA, aspectB).outputPath(meterService(aspectA))
		if err != nil || path != "root.reading" {
			t.Errorf("path=%q err=%v", path, err)
		}
	})

	t.Run("descendant of an aspect matches", func(t *testing.T) {
		path, err := newMarshalTestInfo(t, anyEntry, aspectB, aspectA).outputPath(meterService(aspectASub))
		if err != nil || path != "root.reading" {
			t.Errorf("path=%q err=%v", path, err)
		}
	})

	t.Run("no matching aspect finds nothing", func(t *testing.T) {
		path, err := newMarshalTestInfo(t, anyEntry, aspectA, aspectB).outputPath(meterService(aspectC))
		if err == nil {
			t.Errorf("expected an error, got path %q", path)
		}
	})
}

// A registration that is not any-aspect keeps the AND: a variable carrying one of two aspects
// is not found.
func TestOutputPathAllAspectsStaysAnd(t *testing.T) {
	andEntry := handler.Entry{Name: "and", Aspects: []string{aspectA, aspectB}}
	path, err := newMarshalTestInfo(t, andEntry, aspectA, aspectB).outputPath(meterService(aspectB))
	if err == nil {
		t.Errorf("expected an error, got path %q", path)
	}
}

// Two variables of one service match, the one declared first carries the aspect registered
// last. The aspect registered first has to win, whatever order the repository lists nodes in.
func TestOutputPathAnyAspectPrefersRegistrationOrder(t *testing.T) {
	service := models.Service{
		Id: "s",
		Outputs: []models.Content{{
			ContentVariable: models.ContentVariable{
				Name: "root",
				SubContentVariables: []models.ContentVariable{
					{Name: "later", AspectId: aspectA, FunctionId: marshalTestFunction},
					{Name: "first", AspectId: aspectB, FunctionId: marshalTestFunction},
				},
			},
		}},
	}
	entry := handler.Entry{Name: "any", Aspects: []string{aspectB, aspectA}, MatchAnyAspect: true}
	path, err := newMarshalTestInfo(t, entry, aspectB, aspectA).outputPath(service)
	if err != nil || path != "root.first" {
		t.Errorf("path=%q err=%v", path, err)
	}
}
