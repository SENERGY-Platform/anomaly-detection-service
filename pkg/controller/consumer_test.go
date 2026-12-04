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
	"errors"
	"testing"
	"time"

	"github.com/SENERGY-Platform/anomaly-detection-service/pkg/configuration"
	"github.com/SENERGY-Platform/anomaly-detection-service/pkg/model"
	deviceselectionmodel "github.com/SENERGY-Platform/device-selection/v2/pkg/model"
	"github.com/SENERGY-Platform/device-selection/v2/pkg/model/devicemodel"
	"github.com/SENERGY-Platform/models/go/models"
)

// consumerTestController routes device "d" service "s" to a handler whose service
// protocol is unknown. A message that reaches the handler therefore fails in
// marshal with model.ErrWillBeIgnored, and a message that is skipped returns nil.
func consumerTestController() *Controller {
	return &Controller{
		config: configuration.Config{},
		handler: []HandlerInfo{{
			match: []deviceselectionmodel.Selectable{{
				Device: &deviceselectionmodel.PermSearchDevice{Device: devicemodel.Device{Id: "d"}},
				Services: []devicemodel.Service{{
					Id:         "s",
					ProtocolId: "unknown",
				}},
			}},
			protocols: map[string]models.Protocol{},
		}},
	}
}

func TestHandleConsumerMessageReachesModels(t *testing.T) {
	ctrl := consumerTestController()
	err := ctrl.HandleConsumerMessage(model.ConsumerMessage{
		Message:   []byte(`{"device_id":"d","service_id":"s","value":{"level":1}}`),
		Timestamp: time.Unix(1, 0),
	})
	if !errors.Is(err, model.ErrWillBeIgnored) {
		t.Errorf("expected the value to reach the handler, got err=%v", err)
	}
}

func TestHandleConsumerMessageSkipsCorrections(t *testing.T) {
	messages := map[string]string{
		"correction with value":       `{"device_id":"d","service_id":"s","value":{"level":2},"correction":{"previous":{"level":1},"source":"meter-extractor/jobs/1"}}`,
		"deletion":                    `{"device_id":"d","service_id":"s","value":null,"correction":{"previous":{"level":1}}}`,
		"correction without previous": `{"device_id":"d","service_id":"s","value":{"level":2},"correction":{"source":"meter-extractor/jobs/1"}}`,
	}
	for name, message := range messages {
		t.Run(name, func(t *testing.T) {
			ctrl := consumerTestController()
			err := ctrl.HandleConsumerMessage(model.ConsumerMessage{
				Message:   []byte(message),
				Timestamp: time.Unix(1, 0),
			})
			if err != nil {
				t.Errorf("expected the correction to be skipped without error, got err=%v", err)
			}
		})
	}
}
