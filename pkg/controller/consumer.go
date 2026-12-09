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
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/SENERGY-Platform/anomaly-detection-service/pkg/model"
)

func (this *Controller) updateConsumer(serviceIds []string) error {
	topics := []string{}
	for _, serviceId := range serviceIds {
		topics = append(topics, model.ServiceIdToTopic(serviceId))
	}
	sort.Strings(topics)
	if this.silence != nil {
		this.silence.keepTopics(topics)
	}
	return this.consumer.UpdateTopics(topics)
}

// consumerEnvelope is a device topic message. A message with a correction field
// corrects an earlier value and is not an input for the models.
type consumerEnvelope struct {
	model.EventMessage
	Correction json.RawMessage `json:"correction"`
}

func (this *Controller) HandleConsumerMessage(msg model.ConsumerMessage) (err error) {
	if this.silence != nil {
		this.silence.consumed(msg.Topic, msg.Partition, msg.Offset, msg.HighWaterMark)
	}
	envelope := consumerEnvelope{}
	err = json.Unmarshal(msg.Message, &envelope)
	if err != nil {
		err = fmt.Errorf("unable to unmarshal event: err=%#v msg=%#v", err.Error(), string(msg.Message))
		this.config.GetLogger().Error("unable to unmarshal event", "error", err, "msg", string(msg.Message))
		err = errors.Join(err, model.ErrWillBeIgnored)
		return err
	}
	timestamp := msg.Timestamp
	//no usable timestamp: the zero time, the unix epoch or before
	if timestamp.Unix() <= 0 {
		timestamp = time.Now()
	}
	isCorrection := len(envelope.Correction) > 0
	if this.silence != nil {
		// a correction rewrites an earlier value, the device has not sent anything new
		this.silence.observe(msg.Topic, msg.Partition, silencePair{DeviceId: envelope.DeviceId, ServiceId: envelope.ServiceId}, timestamp, !isCorrection)
	}
	if isCorrection {
		this.config.GetLogger().Debug("skipping correction, models do not take corrections", "device_id", envelope.DeviceId, "service_id", envelope.ServiceId)
		return nil
	}
	eventWithTimestamp := model.EventMessageWithTimestamp{
		EventMessage: envelope.EventMessage,
		Timestamp:    timestamp,
	}
	return this.Send(eventWithTimestamp)
}
