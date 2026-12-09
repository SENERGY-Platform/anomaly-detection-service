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

package model

import (
	"errors"
	"strings"
	"time"
)

type EventMessageWithTimestamp struct {
	EventMessage
	Timestamp time.Time
}

type EventMessage struct {
	DeviceId  string                 `json:"device_id,omitempty"`
	ServiceId string                 `json:"service_id,omitempty"`
	Value     map[string]interface{} `json:"value"`
}

type ConsumerMessage struct {
	Topic     string `json:"topic"`
	Partition int    `json:"partition"`
	Offset    int64  `json:"offset"`
	// HighWaterMark is the offset after the last message of the partition when the message was
	// fetched, 0 if unknown.
	HighWaterMark int64     `json:"high_water_mark"`
	Message       []byte    `json:"message"`
	Timestamp     time.Time `json:"timestamp"`
}

var ErrWithRetry = errors.New("will be retried")
var ErrWillBeIgnored = errors.New("entry will be ignored")

func ServiceIdToTopic(id string) string {
	id = strings.ReplaceAll(id, "#", "_")
	id = strings.ReplaceAll(id, ":", "_")
	return id
}
