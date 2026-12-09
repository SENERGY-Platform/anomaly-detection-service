# Device attributes and the silence check

## Scope

Holds for devices selected through the attribute named by `ANOMALY_DETECTOR_ATTRIBUTE`
(default `anomaly-detector`) with the value `true`. The attributes below are read from the same
device and are prefixed with that name. They are read when the handler register is (re)loaded,
which happens at startup and after every cache invalidation of devices or device types.

The silence check below covers the device services that at least one registered handler selects.
Other services of the same device, such as a status service, are not watched.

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

## anomaly-detector/silence-max-age

Opts the device into the silence check, the only detector that runs without a message: a device
service is reported when nothing has arrived for longer than this Go duration, for example `2h`
or `90m`.

- **Opt-in.** Without the attribute the device is not checked. Devices that report hourly or
  daily would raise false alarms under any common default.
- **Invalid values** (empty, no unit such as `7200`, zero, negative, or two attributes with
  different values) leave the device unchecked and are logged once per device and value.
- **Time base** is the Kafka message time, the time the platform received the message, as for
  all other detectors. A message carrying a correction does not count, and a time ahead of this
  service's clock counts as now.
- **Once per episode.** A silence is reported once, as detector `silence_anom` with the
  description `No value received since <time> UTC.` The next value ends the episode, and a later
  silence is reported again. There is no recovery notification.
- **Exclusion.** `silence_anom` in `anomaly-detector/exclude` switches the check off as well.

### When the clock starts

A service that is newly watched, by a new attribute, a new selection or a store that lost its
data, starts its clock at that moment, so opting in many devices does not report them at once.
A device that stops being watched is forgotten and starts afresh if it is watched again.

### State and restarts

Valkey holds the last receipt per device and service (sorted set `silence_last_receipt`, unix
milliseconds) and the episode already reported (hash `silence_reported`). A restart therefore
neither hides an ongoing silence nor reports a reported one again.

After a restart, values received while the service was down may still wait in Kafka. A service
is therefore only reported once a message of the same topic received after its deadline has been
consumed, or once the service has been running for the max age. Topics with several partitions
can still let a device through early when its partition lags behind the others.

### Configuration

| Variable                 | Default | Meaning                                                 |
|--------------------------|---------|---------------------------------------------------------|
| `SILENCE_SWEEP_INTERVAL` | `5m`    | how often the check runs, a positive Go duration        |

A silence is reported up to one interval after the max age has passed.
