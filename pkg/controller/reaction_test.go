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

import "testing"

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
