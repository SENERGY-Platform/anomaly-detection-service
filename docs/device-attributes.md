# Device attributes

## Scope

Holds for devices selected through the attribute named by `ANOMALY_DETECTOR_ATTRIBUTE`
(default `anomaly-detector`) with the value `true`. The attributes below are read from the same
device and are prefixed with that name. They are read when the handler register is (re)loaded,
which happens at startup and after every cache invalidation of devices or device types.

## anomaly-detector/exclude

A comma-separated list of detector names that are skipped for this device, for example

```
anomaly-detector/exclude = zero_reading_anom_electricity_consumption_total_kwh, jump_back_anom_electricity_consumption_total_kwh
```

- Names are compared exactly after trimming whitespace. A prefix such as `zero_reading` excludes
  nothing, so a typo leaves the detector running rather than switching off more than intended.
- Empty entries are ignored, so a trailing comma does no harm.
- The device stays selected for every other detector, and its topics stay consumed.

Typical use: a pure feed-in meter reads exactly 0 on its consumption register forever, so
`zero_reading_anom_electricity_consumption_total_kwh` would report it constantly. The feed-in
register itself needs no exclusion: zero_reading is not registered for it, because a meter
without feed-in reads zero there by nature.
