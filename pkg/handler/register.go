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

package handler

import (
	"github.com/SENERGY-Platform/marshaller/lib/marshaller/model"
)

var Registry = NewRegister()

type Entry struct {
	Name string
	// DisplayName is what a person is told the detector found. Name keys stored buffers and
	// anomalies and cannot change, so notifications use this instead.
	DisplayName string
	Function    string
	// Aspect is deprecated: use Aspects. It is kept as an alias for an Aspects list with
	// one element, so a registration that names a single aspect keeps its old meaning.
	Aspect  string
	Aspects []string
	// MatchAnyAspect makes Aspects a choice instead of an AND set: a device matching through
	// any one of them is selected, and one matching through several is still handled once.
	MatchAnyAspect bool
	// PreferAspects only decides between several matching variables of one service: one that
	// also carries all of these aspects is read. It does not change which devices are selected.
	PreferAspects []string
	// AvoidAspects excludes variables that carry any of these aspects from being read, so a
	// service whose only match carries one of them is not handled at all.
	AvoidAspects   []string
	Characteristic string
	BufferSize     int
	Handler        Handler
}

// GetAspects returns the aspects of the entry, with the deprecated single Aspect folded in.
// Every reader of an Entry has to use it rather than the fields: Register stores what it was
// given, so an entry from the deprecated Register carries the single field only.
func (this Entry) GetAspects() []string {
	return model.AspectIdsAlias(this.Aspect, this.Aspects)
}

// GetDisplayName returns the DisplayName, or the Name for a registration that left it empty,
// so a notification always has a title.
func (this Entry) GetDisplayName() string {
	if this.DisplayName == "" {
		return this.Name
	}
	return this.DisplayName
}

func (this *Entry) Handle(context Context, values []interface{}) (anomaly bool, description string, err error) {
	return this.Handler.Handle(context, values)
}

type Register struct {
	entries map[string]Entry
}

func NewRegister() *Register {
	return &Register{
		entries: map[string]Entry{},
	}
}

// Register stores the Handler for use by the anomaly-detection-service
//
// Deprecated: use RegisterWithAspects. A single aspect is an alias for an aspect list with
// one element and keeps behaving exactly as it did.
func (this *Register) Register(name string, displayName string, function string, aspect string, characteristic string, bufferSize int, handler Handler) {
	if bufferSize == 0 {
		return
	}
	this.entries[name] = Entry{
		Name:           name,
		DisplayName:    displayName,
		Function:       function,
		Aspect:         aspect,
		Characteristic: characteristic,
		BufferSize:     bufferSize,
		Handler:        handler,
	}
}

// RegisterWithAspects stores the Handler for use by the anomaly-detection-service
//
//	if bufferSize is 0, the handler will not be stored.
//	the bufferSize determines how many values ar send to the handler.
//	the handler will not be called, if the bufferSize is larger than the count of available values
//	the handler will only be called for devices/services with matching functions and aspects (aspect-hierarchy is observed)
//	if no device/service with matching function and aspect is found, the handler will never be called
//	the characteristic determines to what characteristic the incoming values are converted
//
// Several aspects are an AND on one content variable, not a choice between them: the handler
// is called for a value that carries all of them, each covering its own aspect subtree. Two
// aspects of the same hierarchy therefore match nothing, because a content variable carries
// at most one aspect per aspect class.
func (this *Register) RegisterWithAspects(name string, displayName string, function string, aspects []string, characteristic string, bufferSize int, handler Handler) {
	if bufferSize == 0 {
		return
	}
	this.entries[name] = Entry{
		Name:           name,
		DisplayName:    displayName,
		Function:       function,
		Aspects:        aspects,
		Characteristic: characteristic,
		BufferSize:     bufferSize,
		Handler:        handler,
	}
}

// RegisterWithAnyAspect stores the Handler like RegisterWithAspects, with one difference:
// the aspects are alternatives rather than an AND on one content variable, so a registration
// may name two aspects of the same class that no single content variable could carry together.
func (this *Register) RegisterWithAnyAspect(name string, displayName string, function string, aspects []string, characteristic string, bufferSize int, handler Handler) {
	if bufferSize == 0 {
		return
	}
	this.entries[name] = Entry{
		Name:           name,
		DisplayName:    displayName,
		Function:       function,
		Aspects:        aspects,
		MatchAnyAspect: true,
		Characteristic: characteristic,
		BufferSize:     bufferSize,
		Handler:        handler,
	}
}

// RegisterWithPreferredAspects stores the Handler like RegisterWithAspects. When a service has
// several variables matching the aspects, one that also carries all preferAspects is read, and
// otherwise the first match. A variable carrying any of avoidAspects is never read.
func (this *Register) RegisterWithPreferredAspects(name string, displayName string, function string, aspects []string, preferAspects []string, avoidAspects []string, characteristic string, bufferSize int, handler Handler) {
	if bufferSize == 0 {
		return
	}
	this.entries[name] = Entry{
		Name:           name,
		DisplayName:    displayName,
		Function:       function,
		Aspects:        aspects,
		PreferAspects:  preferAspects,
		AvoidAspects:   avoidAspects,
		Characteristic: characteristic,
		BufferSize:     bufferSize,
		Handler:        handler,
	}
}

func (this *Register) List() (result []Entry) {
	for _, entry := range this.entries {
		result = append(result, entry)
	}
	return result
}
