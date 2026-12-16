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

## Per-device detectors

`stuck`, `over_capacity` and `quiet_hours` run only for devices that carry their attribute (stuck
also has a gas default). The keys are configurable and default to the ones other consumers read
from the same devices, so a device is configured once. Like `exclude`, the values are read when
the handler register is (re)loaded, and an invalid value is logged once per device and value and
then counts as absent. All three are registered for electricity and heat consumption (kWh),
electricity generation (kWh), water (litre) and gas (litre), as `stuck_anom_*`,
`over_capacity_anom_*` and `quiet_hours_anom_*`, and can be listed in `anomaly-detector/exclude`.

Times are the time the platform received the message. Local time, for quiet hours and the heating
season, is `LOCAL_TIMEZONE` (default `Europe/Berlin`).

| Variable                | Default                    | Meaning                          |
|-------------------------|----------------------------|----------------------------------|
| `STUCK_HOURS_ATTRIBUTE` | `maintenance/stuck-hours`  | key of the stuck limit           |
| `MAX_PER_HOUR_ATTRIBUTE`| `maintenance/max-per-hour` | key of the over capacity limit   |
| `QUIET_HOURS_ATTRIBUTE` | `maintenance/quiet-hours`  | key of the quiet hours window    |
| `LOCAL_TIMEZONE`        | `Europe/Berlin`            | time zone of quiet hours, season |

## maintenance/stuck-hours

Hours, fractions allowed (`0.5`), after which an unchanged reading is reported although messages
keep arriving.

- **`0` switches the check off** for the device. A negative or unparsable value counts as absent.
- **Default without the attribute:** gas only, 48 hours and only from October to April. Electricity,
  heat, water and generation have no default, because idle periods of any length are normal there
  and heat cannot be told from electricity in the handler. With the attribute the limit holds all
  year.
- **Once per standstill.** The description is `Meter reading has not changed since <time> UTC.`
  A change of the reading ends the standstill, a later one is reported again. The first message
  of a device only stores the reading.
- A message without a value is ignored.

## maintenance/max-per-hour

The most the meter can count in one hour, in the unit read on it: kWh for the kWh detectors,
cubic metres for gas and water, although those arrive in litres. Without the attribute, or with a
value that is zero, negative or invalid, nothing is checked.

- A reading is reported when it rose by more than the limit within one clock hour (UTC), once per
  clock hour. Across a gap of more than an hour between two messages the average per hour over the
  gap is compared with the limit, and the description names that average.
- A falling reading is left to `jump_back`: it only restarts the hour.
- The description is `Meter reading rose by <amount> <kWh|m³> within an hour, more than the meter
  can measure (<limit> <kWh|m³>).`

## maintenance/quiet-hours

Local hours in which no value is expected, as `<from>-<to>` with integers from 0 to 23, for example
`0-6` or `22-5` across midnight. The window runs from the start of hour `from` to the start of
hour `to`. `from` equal to `to`, or anything unparsable, switches the check off, as does a missing
attribute.

- **Once per night.** A night across midnight belongs to the evening it began on, so a value at
  02:00 in `22-5` counts for the previous date.
- The description is `Value received at <HH:MM> within the quiet hours <from>–<to>.`, in local time.
- A message without a value is ignored.

## anomaly-detector/silence-max-age

Opts the device into the silence check, the only detector that runs without a message: a device
is reported when one of its watched services has received nothing for longer than this Go
duration, for example `2h` or `90m`.

- **Opt-in.** Without the attribute the device is not checked. Devices that report hourly or
  daily would raise false alarms under any common default.
- **Invalid values** (empty, no unit such as `7200`, zero, negative, or two attributes with
  different values) leave the device unchecked and are logged once per device and value.
- **Time base** is the Kafka message time, the time the platform received the message, as for
  all other detectors. A message carrying a correction does not count, and a time ahead of this
  service's clock counts as now.
- **Once per device and episode.** A silence is reported once, as detector `silence_anom` with
  the description `No value received since <time> UTC.` The episode and the stored service are
  those of the silent service with the oldest last receipt, so services that stop together raise
  one report. A service falling silent while another one already is belongs to the same episode.
  When the oldest one sends again, the device is back: services still silent count from that sweep
  on and are reported only if they stay silent for the max age, as a new episode. There is no
  recovery notification.
- **Exclusion.** `silence_anom` in `anomaly-detector/exclude` switches the check off as well.

### When the clock starts

A service that is newly watched, by a new attribute, a new selection or a store that lost its
data, starts its clock at that moment, so opting in many devices does not report them at once.
A device that stops being watched is forgotten and starts afresh if it is watched again.

### State and restarts

Valkey holds, per device and service, the last receipt (sorted set `silence_last_receipt`, unix
milliseconds) and the Kafka partition its values arrive on (hash `silence_partition`), and per
device the episode already reported (hash `silence_reported`) and when it ended (hash
`silence_resumed`). A restart therefore neither hides an ongoing silence nor reports a reported
one again.

After a restart, values received while the service was down may still wait in Kafka. A service is
therefore only reported once a message received after its deadline has been consumed from its own
partition, or once the service has been running for the max age. The second rule covers a
partition that carries no other device, and a service that has never sent since it was watched,
whose partition is unknown. A backlog that takes longer than the max age to consume can still
cause false reports.

### Stalled consumption

Every consumed message carries the high-water mark of its partition, so the service knows whether
messages were left behind it. While a partition had messages left and no new offset has been
consumed for the max age, nothing is reported and a warning `consumption has stalled, silence not
reported` is logged per sweep. A consumer stuck in a backlog would otherwise make every watched
device look silent at once.

Without messages left, no messages mean the devices are quiet, and they are reported: an ingest
that stops for all of them is the main case the check exists for. A broker outage counts the same
way. A stall that begins while the consumer is caught up, such as a hanging rebalance, is not seen,
because no message reports the messages that pile up afterwards.

### Known limits

- **Valkey restored from an older state** brings back older last receipts. Watched services then
  look silent since that state and can be reported falsely once.
- **Device-selection lists at most 1000 devices per query.** Devices beyond that are not selected
  and not watched. When the listing shifts and they are selected later, their clocks start only
  then, which delays a report.
- **More than one replica.** Each replica sees the partitions assigned to it only. For a device on
  another replica's partition the backlog guard falls back to the uptime rule, and the stall guard
  does not see that partition's lag. The reported marker in Valkey still keeps both replicas from
  reporting the same episode twice.

### Configuration

| Variable                 | Default | Meaning                                                 |
|--------------------------|---------|---------------------------------------------------------|
| `SILENCE_SWEEP_INTERVAL` | `5m`    | how often the check runs, a positive Go duration        |

A silence is reported up to one interval after the max age has passed.
