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
	"context"
	"fmt"
	"log"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/SENERGY-Platform/anomaly-detection-service/pkg/configuration"
	"github.com/SENERGY-Platform/anomaly-detection-service/pkg/controller/anomalystore"
	"github.com/SENERGY-Platform/anomaly-detection-service/pkg/controller/consumer"
	"github.com/SENERGY-Platform/anomaly-detection-service/pkg/handler"
	"github.com/SENERGY-Platform/anomaly-detection-service/pkg/model"
	"github.com/SENERGY-Platform/converter/lib/converter"
	devicerepo "github.com/SENERGY-Platform/device-repository/v2/lib/client"
	"github.com/SENERGY-Platform/device-selection/v2/pkg/client"
	deviceselectionmodel "github.com/SENERGY-Platform/device-selection/v2/pkg/model"
	marshallerconfig "github.com/SENERGY-Platform/marshaller/lib/config"
	marshallermodel "github.com/SENERGY-Platform/marshaller/lib/marshaller/model"
	marshaller "github.com/SENERGY-Platform/marshaller/lib/marshaller/v2"
	"github.com/SENERGY-Platform/models/go/models"
	"github.com/SENERGY-Platform/service-commons/pkg/cache/invalidator"
	"github.com/SENERGY-Platform/service-commons/pkg/kafka"
	"github.com/SENERGY-Platform/service-commons/pkg/signal"
	"github.com/valkey-io/valkey-go"
)

type Controller struct {
	config           configuration.Config
	mux              sync.RWMutex
	handler          []HandlerInfo
	selectionClient  client.Client
	deviceRepoClient devicerepo.Interface
	anomalyStore     *anomalystore.Mongo
	valKeyClient     valkey.Client
	marshaller       *marshaller.Marshaller
	debounce         *Debounce
	consumer         *consumer.ManagedKafkaConsumer
	silence          *silenceWatch
	meterSwaps       meterSwapLookup
	meterSwapWindow  time.Duration
	settings         handler.Settings
}

func handlerSettings(config configuration.Config) (handler.Settings, error) {
	location, err := config.GetLocalLocation()
	if err != nil {
		return handler.Settings{}, err
	}
	return handler.Settings{
		Location:      location,
		StuckHoursKey: config.GetStuckHoursAttribute(),
		MaxPerHourKey: config.GetMaxPerHourAttribute(),
		QuietHoursKey: config.GetQuietHoursAttribute(),
	}, nil
}

func StartController(ctx context.Context, wg *sync.WaitGroup, config configuration.Config, register *handler.Register) (controller *Controller, err error) {
	selectionClient := client.NewClient(config.DeviceSelectionUrl, client.Options{})
	repoClient := devicerepo.NewClient(config.DeviceRepositoryUrl, nil)

	valkeyClient, err := valkey.NewClient(valkey.ClientOption{InitAddress: []string{config.ValKeyUrl}})
	if err != nil {
		config.GetLogger().Error("unable to create valkey client", "error", err)
		return controller, err
	}

	conv, err := converter.New()
	if err != nil {
		config.GetLogger().Error("unable to create converter", "error", err)
		return controller, err
	}

	s := &signal.Broker{}
	conceptrepo, err := NewConceptRepo(ctx, wg, config, s)
	if err != nil {
		config.GetLogger().Error("unable to create concept repo", "error", err)
		return controller, err
	}

	m := marshaller.New(marshallerconfig.Config{}, converterAdapter{conv}, conceptrepo)

	anomalyStore, err := anomalystore.New(config)
	if err != nil {
		config.GetLogger().Error("unable to create anomalystore", "error", err)
		return controller, err
	}

	controller = &Controller{
		config:           config,
		mux:              sync.RWMutex{},
		handler:          nil,
		selectionClient:  selectionClient,
		deviceRepoClient: repoClient,
		valKeyClient:     valkeyClient,
		anomalyStore:     anomalyStore,
		marshaller:       m,
		debounce:         &Debounce{Duration: 2 * time.Second}, //to prevent to many reloads if a series of changes happens
		consumer: consumer.NewManagedKafkaConsumer(config, func(topic string, err error) {
			config.GetLogger().Error("FATAL: error while consuming topic", "topic", topic, "error", err)
			log.Fatalf("FATAL: error while consuming topic %s: %v\n", topic, err)
		}),
	}

	silenceSweepInterval, err := config.GetSilenceSweepInterval()
	if err != nil {
		config.GetLogger().Error("invalid silence sweep interval", "error", err)
		return controller, err
	}
	controller.meterSwapWindow, err = config.GetMeterSwapWindow()
	if err != nil {
		config.GetLogger().Error("invalid meter swap window", "error", err)
		return controller, err
	}
	controller.settings, err = handlerSettings(config)
	if err != nil {
		config.GetLogger().Error("invalid local timezone", "error", err)
		return controller, err
	}
	controller.meterSwaps = newMeterSwaps(config.DeviceRepositoryUrl, InternalAdminToken)

	reactor := &HandlerInfo{config: config, deviceRepoClient: repoClient, anomalyStore: anomalyStore}
	controller.silence = newSilenceWatch(&valkeySilenceStore{client: valkeyClient}, func(pair silencePair, since time.Time, now time.Time) error {
		return reactor.reactToAnomaly(SilenceDetectorName, silenceDisplayName, pair.DeviceId, pair.ServiceId, silenceDescription(since), now.Unix())
	}, time.Now, config.GetLogger())

	controller.consumer.SetOutputCallback(controller.HandleConsumerMessage)

	for _, h := range register.List() {
		config.GetLogger().Info("start with known handler", "handler", h.Name)
	}

	serviceIDs, err := controller.LoadRegister(register)
	if err != nil {
		config.GetLogger().Error("unable to LoadRegister", "error", err)
		return controller, err
	}

	err = controller.updateConsumer(serviceIDs)
	if err != nil {
		config.GetLogger().Error("unable to updateConsumer", "error", err)
		return controller, err
	}

	controller.silence.run(ctx, wg, silenceSweepInterval)

	err = invalidator.StartCacheInvalidatorAll(ctx, kafka.Config{
		KafkaUrl:    config.KafkaUrl,
		StartOffset: kafka.LastOffset,
		Wg:          wg,
		InitTopic:   config.InitTopics,
	}, config.CacheInvalidationKafkaTopics, s)
	if err != nil {
		config.GetLogger().Error("unable to StartCacheInvalidatorAll", "error", err)
		return nil, err
	}

	s.Sub("reload", signal.Known.CacheInvalidationAll, func(value string, wg *sync.WaitGroup) {
		controller.debounce.Do(func() {
			serviceIDs, err = controller.LoadRegister(register)
			if err != nil {
				config.GetLogger().Error("FATAL: unable to refresh register", "error", err)
				log.Fatalln("ERROR: unable to refresh register", err)
				return
			}
			err = controller.updateConsumer(serviceIDs)
			if err != nil {
				config.GetLogger().Error("FATAL: unable to update kafka consumer", "error", err)
				log.Fatalln("FATAL: unable to update kafka consumer", err)
				return
			}
		})
	})

	wg.Add(1)
	go func() {
		defer wg.Done()
		<-ctx.Done()
		s.Unsub("reload")
		controller.consumer.Stop()
		controller.anomalyStore.Disconnect()
	}()

	return controller, nil
}

func (this *Controller) Send(msg model.EventMessageWithTimestamp) (err error) {
	this.mux.RLock()
	defer this.mux.RUnlock()
	for _, entry := range this.handler {
		err = entry.Send(msg)
		if err != nil {
			return err
		}
	}
	return nil
}

// InternalAdminToken is expired and invalid. but because this service does not validate the received tokens,
// it may be used by trusted internal services which are within the same network (kubernetes cluster).
// requests with this token may not be routed over an ingres with token validation
const InternalAdminToken = devicerepo.InternalAdminToken

func (this *Controller) LoadRegister(register *handler.Register) (serviceIds []string, err error) {
	this.mux.Lock()
	defer this.mux.Unlock()
	if register == nil {
		register = handler.Registry
	}
	this.handler = []HandlerInfo{}
	consumed := []deviceselectionmodel.Selectable{}

	protocols := map[string]models.Protocol{}
	protocolList, err, _ := this.deviceRepoClient.ListProtocols(InternalAdminToken, 9999, 0, "name.asc")
	if err != nil {
		this.config.GetLogger().Error("unable to ListProtocols", "error", err)
		return nil, err
	}
	for _, protocol := range protocolList {
		protocols[protocol.Id] = protocol
	}

	for _, h := range register.List() {
		selectables, err := this.getSelectables(h)
		if err != nil {
			return nil, err
		}
		this.config.GetLogger().Debug("found selectables", "handler", h.Name, "count", len(selectables))
		consumed = mergeSelectables(consumed, selectables)
		match := []deviceselectionmodel.Selectable{}
		for _, selectable := range selectables {
			if selectable.Device != nil && this.hasAnomalyDetectorAttribute(selectable.Device) {
				for _, s := range selectable.Services {
					if !slices.Contains(serviceIds, s.Id) {
						serviceIds = append(serviceIds, s.Id)
					}
				}
				// the topics stay consumed: another handler or the silence check may still need them
				if this.excludesDetector(selectable.Device, h.Name) {
					this.config.GetLogger().Debug("device excludes handler", "handler", h.Name, "device_id", selectable.Device.Id)
					continue
				}
				match = append(match, selectable)
			}
		}
		this.config.GetLogger().Debug("found matches", "handler", h.Name, "match-count", len(match), "service-count", len(serviceIds))
		entry, err := this.createRouterEntry(h, match, protocols)
		if err != nil {
			return nil, err
		}
		this.handler = append(this.handler, entry)
	}
	if this.silence != nil {
		this.silence.setTargets(this.silenceTargets(consumed))
	}
	return serviceIds, nil
}

// getSelectables finds the devices and services a handler is called for. The aspects of an
// entry that matches any of them are queried one by one, because the device-selection reads
// several aspect ids of one criteria as an AND and would select nothing for such an entry.
func (this *Controller) getSelectables(h handler.Entry) (result []deviceselectionmodel.Selectable, err error) {
	aspectIds := h.GetAspects()
	if !h.MatchAnyAspect || len(aspectIds) < 2 {
		return this.getSelectablesByCriteria(h.Function, aspectIds)
	}
	for _, aspectId := range aspectIds {
		selectables, err := this.getSelectablesByCriteria(h.Function, []string{aspectId})
		if err != nil {
			return nil, err
		}
		result = mergeSelectables(result, selectables)
	}
	return result, nil
}

func (this *Controller) getSelectablesByCriteria(functionId string, aspectIds []string) ([]deviceselectionmodel.Selectable, error) {
	selectables, _, err := this.selectionClient.GetSelectables(context.Background(), InternalAdminToken, []models.DeviceGroupFilterCriteria{
		{
			Interaction: models.EVENT,
			FunctionId:  functionId,
			AspectIds:   aspectIds,
		},
	}, &client.GetSelectablesOptions{
		IncludeGroups:               false,
		IncludeImports:              false,
		IncludeDevices:              true,
		IncludeIdModified:           false,
		WithLocalDeviceIds:          nil,
		FilterByDeviceAttributeKeys: []string{this.config.AnomalyDetectorAttribute},
	})
	if err != nil {
		this.config.GetLogger().Error("unable to GetSelectables", "aspect-ids", aspectIds, "error", err)
		return nil, err
	}
	return selectables, nil
}

// mergeSelectables keeps one entry per device and unions its services, so a device found
// through two aspects is handled once: HandlerInfo.Send stops at the first entry of a device,
// and a second entry would mean a second buffer and a second anomaly for the same reading.
// Entries without a device are dropped, they carry no device id to merge on.
func mergeSelectables(into []deviceselectionmodel.Selectable, add []deviceselectionmodel.Selectable) []deviceselectionmodel.Selectable {
	for _, selectable := range add {
		if selectable.Device == nil {
			continue
		}
		index := slices.IndexFunc(into, func(known deviceselectionmodel.Selectable) bool {
			return known.Device != nil && known.Device.Id == selectable.Device.Id
		})
		if index < 0 {
			// the services are cloned because a later merge appends to them, which must not
			// reach the backing array the caller still holds
			selectable.Services = slices.Clone(selectable.Services)
			into = append(into, selectable)
			continue
		}
		for _, service := range selectable.Services {
			if !slices.ContainsFunc(into[index].Services, func(known models.Service) bool { return known.Id == service.Id }) {
				into[index].Services = append(into[index].Services, service)
			}
		}
	}
	return into
}

func (this *Controller) createRouterEntry(h handler.Entry, match []deviceselectionmodel.Selectable, protocols map[string]models.Protocol) (HandlerInfo, error) {
	aspectNodes, err := this.getAspectNodes(h.GetAspects())
	if err != nil {
		return HandlerInfo{}, err
	}
	preferNodes, err := this.getAspectNodes(h.PreferAspects)
	if err != nil {
		return HandlerInfo{}, err
	}
	avoidNodes, err := this.getAspectNodes(h.AvoidAspects)
	if err != nil {
		return HandlerInfo{}, err
	}
	return HandlerInfo{
		preferNodes:      preferNodes,
		avoidNodes:       avoidNodes,
		config:           this.config,
		handler:          h,
		match:            match,
		protocols:        protocols,
		marshaller:       this.marshaller,
		aspectNodes:      aspectNodes,
		valKeyClient:     this.valKeyClient,
		deviceRepoClient: this.deviceRepoClient,
		anomalyStore:     this.anomalyStore,
		meterSwaps:       this.meterSwaps,
		meterSwapWindow:  this.meterSwapWindow,
		settings:         this.settings,
	}, nil
}

// getAspectNodes loads the nodes of the aspects a handler filters by. The nodes have to come
// from the device-repository and not be built here: the child and descendent ids they carry
// are what lets an aspect cover its subtree, and a node without them matches only itself.
//
// The ids filter of the listing is used rather than the client's GetAspectNodesByIdList: that
// method posts a bare array while the endpoint it calls expects {"ids": [...]}, so it answers
// 400 against its own service (device-repository v2.2.1).
//
// The listing is sorted by name, so the nodes are put back in the order of aspectIds: an
// any-aspect handler tries its aspects in registration order.
//
// An aspect that resolves to no node is an error rather than a node that matches nothing,
// because a handler registered for a misspelled aspect would otherwise silently never run.
func (this *Controller) getAspectNodes(aspectIds []string) (result []models.AspectNode, err error) {
	if len(aspectIds) == 0 {
		return nil, nil
	}
	result, _, err, _ = this.deviceRepoClient.ListAspectNodes(devicerepo.AspectListOptions{Ids: aspectIds})
	if err != nil {
		this.config.GetLogger().Error("unable to ListAspectNodes", "aspect-ids", aspectIds, "error", err)
		return nil, err
	}
	missing := []string{}
	for _, aspectId := range aspectIds {
		if !marshallermodel.ContainsAspectNode(result, aspectId) {
			missing = append(missing, aspectId)
		}
	}
	if len(missing) > 0 {
		err = fmt.Errorf("unknown aspect ids: %v", strings.Join(missing, ", "))
		this.config.GetLogger().Error("unable to get aspect nodes", "aspect-ids", aspectIds, "error", err)
		return nil, err
	}
	ordered := make([]models.AspectNode, 0, len(aspectIds))
	for _, aspectId := range aspectIds {
		index := slices.IndexFunc(result, func(node models.AspectNode) bool { return node.Id == aspectId })
		ordered = append(ordered, result[index])
	}
	return ordered, nil
}

func (this *Controller) hasAnomalyDetectorAttribute(device *deviceselectionmodel.PermSearchDevice) bool {
	if device == nil {
		return false
	}
	for _, attr := range device.Attributes {
		if attr.Key == this.config.AnomalyDetectorAttribute && strings.ToLower(strings.TrimSpace(attr.Value)) == "true" {
			return true
		}
	}
	return false
}

// excludesDetector reports whether the device lists the detector in its exclude attribute
// (see excludeAttributeKey). Names are compared exactly after trimming, so a prefix such as
// "zero_reading" excludes nothing.
func (this *Controller) excludesDetector(device *deviceselectionmodel.PermSearchDevice, detectorName string) bool {
	if device == nil {
		return false
	}
	key := this.excludeAttributeKey()
	for _, attr := range device.Attributes {
		if attr.Key != key {
			continue
		}
		for _, name := range strings.Split(attr.Value, ",") {
			if strings.TrimSpace(name) == detectorName {
				return true
			}
		}
	}
	return false
}

// excludeAttributeKey is the device attribute holding a comma-separated list of detector names
// that are skipped for the device.
func (this *Controller) excludeAttributeKey() string {
	return this.config.AnomalyDetectorAttribute + "/exclude"
}

// converterAdapter gives the local converter the context-taking signature marshaller v0.4 expects.
type converterAdapter struct {
	converter *converter.Converter
}

func (this converterAdapter) Cast(_ context.Context, in interface{}, from marshaller.CharacteristicId, to marshaller.CharacteristicId) (interface{}, error) {
	return this.converter.Cast(in, from, to)
}

func (this converterAdapter) CastWithExtension(_ context.Context, in interface{}, from marshaller.CharacteristicId, to marshaller.CharacteristicId, extensions []models.ConverterExtension) (interface{}, error) {
	return this.converter.CastWithExtension(in, from, to, extensions)
}

// AnomalyStore is the store the API reads from.
func (this *Controller) AnomalyStore() *anomalystore.Mongo {
	return this.anomalyStore
}
