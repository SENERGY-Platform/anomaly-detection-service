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
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"

	devicerepo "github.com/SENERGY-Platform/device-repository/v2/lib/client"
)

func (this *HandlerInfo) reactToAnomaly(handlerName string, displayName string, deviceId string, serviceId string, desc string, timestamp int64) (err error) {
	err = errors.Join(err, this.notify(displayName, deviceId, desc))
	err = errors.Join(err, this.storeAnomalyState(handlerName, deviceId, serviceId, desc, timestamp))
	return err
}

type Notification struct {
	UserId  string `json:"userId" bson:"userId"`
	Title   string `json:"title" bson:"title"`
	Message string `json:"message" bson:"message"`
	Topic   string `json:"topic" bson:"topic"`
}

// notificationFor builds the notification text. The notifier deduplicates on title, message
// and topic, so the device id in the message keeps the hash unique per device, and the service
// is left out on purpose: services of one device under one detector share a notification.
func notificationFor(displayName string, deviceName string, deviceId string, desc string) (title string, message string) {
	return displayName, fmt.Sprintf("%v (%v)\n%v", deviceName, deviceId, desc)
}

// notifyTimeout bounds a notification, because http.DefaultClient has none and a hanging notifier
// would otherwise block the consumer or the silence sweep for good.
var notifyTimeout = 5 * time.Second

func (this *HandlerInfo) notify(displayName string, deviceId string, desc string) error {
	device, err, _ := this.deviceRepoClient.ReadExtendedDevice(deviceId, InternalAdminToken, devicerepo.READ, false)
	if err != nil {
		return fmt.Errorf("unable to get device id=%#v err=%w", deviceId, err)
	}
	title, message := notificationFor(displayName, device.DisplayName, device.Id, desc)
	msg := Notification{
		UserId:  device.OwnerId,
		Title:   title,
		Message: message,
		Topic:   this.config.NotificationTopic,
	}
	b := new(bytes.Buffer)
	err = json.NewEncoder(b).Encode(msg)
	if err != nil {
		return err
	}
	endpoint := this.config.NotificationUrl + "/notifications?ignore_duplicates_within_seconds=" + strconv.FormatInt(this.config.NotificationsIgnoreDuplicatesWithinS, 10)
	this.config.GetLogger().Debug("send notification", "userId", msg.UserId, "endpoint", endpoint, "msg", msg)
	ctx, cancel := context.WithTimeout(context.Background(), notifyTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "POST", endpoint, b)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		respMsg, _ := io.ReadAll(resp.Body)
		this.config.GetLogger().Error("unexpected response status from notifier", "status", resp.StatusCode, "body", string(respMsg))
		return errors.New("unexpected response status from notifier " + resp.Status)
	}
	return nil
}

func (this *HandlerInfo) storeAnomalyState(handlerName string, deviceId string, serviceId string, desc string, timestamp int64) error {
	return this.anomalyStore.StoreAnomaly(handlerName, deviceId, serviceId, desc, timestamp)
}
