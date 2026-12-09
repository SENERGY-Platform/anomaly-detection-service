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
	"errors"
	"fmt"
	"slices"

	"github.com/SENERGY-Platform/anomaly-detection-service/pkg/model"
	"github.com/SENERGY-Platform/device-selection/v2/pkg/model/devicemodel"
	"github.com/SENERGY-Platform/models/go/models"
)

func (this *HandlerInfo) marshal(rawValue map[string]interface{}, service devicemodel.Service) (value interface{}, err error) {
	protocol, ok := this.protocols[service.ProtocolId]
	if !ok {
		return value, fmt.Errorf("unknown service protocol: %s -> %w", service.ProtocolId, model.ErrWillBeIgnored)
	}
	path, err := this.outputPath(service)
	if err != nil {
		return value, err
	}
	return this.marshaller.Unmarshal(context.Background(), protocol, service, this.handler.Characteristic, path, nil, rawValue)
}

// outputPath finds the path of the variable the handler reads. For an any-aspect entry the
// aspect nodes are alternatives: the marshaller reads several nodes as an AND, so it is asked
// once per node and the first node that yields a path wins. The nodes are in registration order,
// which getAspectNodes guarantees.
func (this *HandlerInfo) outputPath(service devicemodel.Service) (string, error) {
	var paths []string
	if this.handler.MatchAnyAspect && len(this.aspectNodes) > 1 {
		for _, node := range this.aspectNodes {
			paths = this.outputPaths(service, []models.AspectNode{node})
			if len(paths) > 0 {
				break
			}
		}
	} else {
		paths = this.outputPaths(service, this.aspectNodes)
	}
	if len(paths) > 1 {
		this.config.GetLogger().Warn("only first path found by FunctionId and AspectNodes is used for Unmarshal", "service_id", service.Id, "paths", paths)
	}
	if len(paths) == 0 {
		return "", errors.New("no output path found for criteria")
	}
	return paths[0], nil
}

// outputPaths asks the marshaller for the paths matching the nodes, first narrowed to variables
// that also carry the preferred aspects. The narrowed query is an AND, so it can only drop paths,
// and the unnarrowed query keeps the result of an entry without a preference unchanged. Paths of
// variables carrying an avoided aspect are dropped from both.
func (this *HandlerInfo) outputPaths(service devicemodel.Service, nodes []models.AspectNode) []string {
	if len(this.preferNodes) > 0 {
		narrowed := append(slices.Clone(nodes), this.preferNodes...)
		if paths := this.withoutAvoided(service, nodes, this.marshaller.GetOutputPaths(service, this.handler.Function, narrowed)); len(paths) > 0 {
			return paths
		}
	}
	return this.withoutAvoided(service, nodes, this.marshaller.GetOutputPaths(service, this.handler.Function, nodes))
}

// withoutAvoided drops the paths whose variable also carries one of the avoided aspects.
func (this *HandlerInfo) withoutAvoided(service devicemodel.Service, nodes []models.AspectNode, paths []string) []string {
	if len(this.avoidNodes) == 0 || len(paths) == 0 {
		return paths
	}
	avoided := []string{}
	for _, node := range this.avoidNodes {
		avoided = append(avoided, this.marshaller.GetOutputPaths(service, this.handler.Function, append(slices.Clone(nodes), node))...)
	}
	return slices.DeleteFunc(slices.Clone(paths), func(path string) bool { return slices.Contains(avoided, path) })
}
