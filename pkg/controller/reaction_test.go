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
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/SENERGY-Platform/anomaly-detection-service/pkg/configuration"
	devicerepo "github.com/SENERGY-Platform/device-repository/v2/lib/client"
	devicerepomodel "github.com/SENERGY-Platform/device-repository/v2/lib/model"
	"github.com/SENERGY-Platform/models/go/models"
)

func TestNotificationFor(t *testing.T) {
	tests := []struct {
		name            string
		displayName     string
		deviceName      string
		deviceId        string
		desc            string
		expectedTitle   string
		expectedMessage string
	}{
		{
			name:            "title is the display name, message carries device and description",
			displayName:     "Meter reading jumped back",
			deviceName:      "Wärme 01",
			deviceId:        "urn:infai:ses:device:1",
			desc:            "Meter reading jumped back.",
			expectedTitle:   "Meter reading jumped back",
			expectedMessage: "Wärme 01 (urn:infai:ses:device:1)\nMeter reading jumped back.",
		},
		{
			name:            "same detector on another device differs in the message",
			displayName:     "Meter reading jumped back",
			deviceName:      "Wärme 02",
			deviceId:        "urn:infai:ses:device:2",
			desc:            "Meter reading jumped back.",
			expectedTitle:   "Meter reading jumped back",
			expectedMessage: "Wärme 02 (urn:infai:ses:device:2)\nMeter reading jumped back.",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			title, message := notificationFor(test.displayName, test.deviceName, test.deviceId, test.desc)
			if title != test.expectedTitle {
				t.Errorf("unexpected title\ne=%q\na=%q\n", test.expectedTitle, title)
			}
			if message != test.expectedMessage {
				t.Errorf("unexpected message\ne=%q\na=%q\n", test.expectedMessage, message)
			}
		})
	}
}

// deviceReadRepo answers device reads and nothing else.
type deviceReadRepo struct {
	devicerepo.Interface
}

func (deviceReadRepo) ReadExtendedDevice(id string, _ string, _ devicerepomodel.AuthAction, _ bool) (models.ExtendedDevice, error, int) {
	return models.ExtendedDevice{Device: models.Device{Id: id, Name: id, OwnerId: "owner"}}, nil, 200
}

// A notifier that never answers must not block the caller: the consumer and the silence sweep
// both wait for notify.
func TestNotifyTimesOut(t *testing.T) {
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer server.Close()
	defer close(release)

	previous := notifyTimeout
	notifyTimeout = 200 * time.Millisecond
	defer func() { notifyTimeout = previous }()

	info := &HandlerInfo{config: configuration.Config{NotificationUrl: server.URL}, deviceRepoClient: deviceReadRepo{}}
	done := make(chan error, 1)
	go func() { done <- info.notify("Display", "d", "desc") }()
	select {
	case err := <-done:
		if err == nil {
			t.Error("expected a timeout error")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("notify did not return although the notifier hangs")
	}
}
