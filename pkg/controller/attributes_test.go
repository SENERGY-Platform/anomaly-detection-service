package controller

import (
	"reflect"
	"testing"

	"github.com/SENERGY-Platform/anomaly-detection-service/pkg/configuration"
	deviceselectionmodel "github.com/SENERGY-Platform/device-selection/v2/pkg/model"
	"github.com/SENERGY-Platform/models/go/models"
)

func TestDeviceAttributes(t *testing.T) {
	first := attributedSelectable("d1", map[string]string{"maintenance/stuck-hours": "12"}, "s1")
	first.Device.Attributes = append(first.Device.Attributes, models.Attribute{Key: "maintenance/stuck-hours", Value: "24"})
	info := &HandlerInfo{match: []deviceselectionmodel.Selectable{first, attributedSelectable("d2", map[string]string{"other": "x"}, "s2")}}

	expected := map[string]string{testDetectorAttribute: "true", "maintenance/stuck-hours": "24"}
	if actual := info.deviceAttributes("d1"); !reflect.DeepEqual(actual, expected) {
		t.Errorf("expected the last value of a repeated key\ne=%#v\na=%#v", expected, actual)
	}
	if actual := info.deviceAttributes("d2"); actual["other"] != "x" || actual["maintenance/stuck-hours"] != "" {
		t.Errorf("expected only the attributes of d2, got %#v", actual)
	}
	if actual := info.deviceAttributes("unknown"); len(actual) != 0 {
		t.Errorf("expected no attributes for an unmatched device, got %#v", actual)
	}
}

func TestHandlerSettings(t *testing.T) {
	settings, err := handlerSettings(configuration.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if settings.StuckHoursKey != "maintenance/stuck-hours" || settings.MaxPerHourKey != "maintenance/max-per-hour" || settings.QuietHoursKey != "maintenance/quiet-hours" {
		t.Errorf("unexpected default keys: %#v", settings)
	}
	if settings.Location == nil || settings.Location.String() != "Europe/Berlin" {
		t.Errorf("unexpected default location: %v", settings.Location)
	}
	settings, err = handlerSettings(configuration.Config{StuckHoursAttribute: "x/stuck", LocalTimezone: "UTC"})
	if err != nil || settings.StuckHoursKey != "x/stuck" || settings.Location.String() != "UTC" {
		t.Errorf("config values not taken: %#v, %v", settings, err)
	}
	if _, err = handlerSettings(configuration.Config{LocalTimezone: "Nowhere/Land"}); err == nil {
		t.Error("expected an error for an unknown time zone")
	}
}
