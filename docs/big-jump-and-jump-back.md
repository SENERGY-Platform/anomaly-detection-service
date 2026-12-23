# How big_jump, jump_back and zero_reading decide

## Scope

Holds for the handlers `big_jump_*`, `jump_back_*` and `zero_reading_*` in `pkg/handler`, which watch meter
totals: energy in kWh, water and gas volume in liters. Both assume a meter that only counts up
and reports its total rounded to a fixed step.

The feed-in register of an electricity meter (OBIS 2.8.0) is watched by
`big_jump_anom_electricity_generation_kwh` and `jump_back_anom_electricity_generation_kwh`. They
select through aspect Generation, prefer a variable that also carries Total and never read one
that carries Today, a daily counter resetting at midnight, see
[Aspects arrive as a list](aspects-arrive-as-a-list.md). A service whose only energy variable is
the feed-in counter, such as a separate export service or an inverter, is also read by the
`*_electricity_consumption_total_kwh` registrations through Electricity or Total, so its anomalies
are stored under both names. zero_reading has no feed-in registration, because a meter without
feed-in reads zero there by nature.

A jump_back or big_jump that follows a meter swap recorded in the device-repository is not
reported, see [Meter swaps do not raise jump_back or big_jump](meter-swaps.md).

**Not this** for values that rise and fall by nature, such as power or temperature: neither
handler is registered for them, and a falling value is normal there.

All times are those at which the platform received a message (the Kafka message time), not
those at which the device measured. For devices whose messages regularly arrive late or
bundled, the big_jump test cannot be trusted, see [Known limits](#known-limits). Other handlers
were not checked against this document.

## Notation

Per device and service:

| Symbol | Meaning |
|---|---|
| `Z_i` | meter reading in message `i` |
| `t_i` | time the platform received message `i` |
| `d_i = Z_i − Z_{i−1}` | increment since the previous message |
| `Δt_i = t_i − t_{i−1}` | time since the previous message |
| `T_i` | time the platform first received the value `Z_{i−1}`, so the time of the last change |
| `q` | resolution: the step the meter rounds to, for example 0.001 kWh |

A meter that rounds down reports `Z_i = q·⌊E(t_i)/q⌋` for its true total `E`. So `d_i` differs
from the true consumption between two messages by less than one step `q`.

## big_jump

### The test

After the learning phase, a message is reported as a big jump if

```
d_i > P_max · Δt_i + 2·q̂
```

or, if the previous message repeated a value,

```
d_i > max(P_max · Δt_i, min(P_max · min(t_i − T_i, 30 min), S_max)) + 2·q̂
```

- `q̂` estimates `q`: the smallest increment above zero seen so far.
- `P_max` is a high but still plausible counting speed of this meter, "power" for short, in the
  meter's unit per second: `P_max = 1.5 · Q99`, where `Q99` is the 99 % quantile of the window
  powers `R_k` of the last 7 days.
- `S_max` is `1.5 · Q99` of the largest increment after a repeated value in each hour of the last
  7 days. It is left out until 20 such hours are known.

Some readers send more often than they get a new value from the meter and repeat the last one in
between, for example every minute with a new value every 5 minutes, or every 5 minutes with one
every 2 hours. The increment then covers the time since the last change, not only `Δt_i`. That time
counts up to 30 minutes, the length of the longest window `P_max` is learned from. `S_max` keeps
the test sharp for a meter that stands still because nothing is consumed: it allows what this
meter usually adds after a repeated value, not what its highest power could add.

If the true power stays below `P_max` between two messages, then `d_i < P_max · Δt_i + q`. An
increment above this bound cannot come from consumption. The second step of the allowance is a
reserve for receive times that are slightly off.

### Window powers

`P_max` is estimated from windows, not from single messages, because rounding dominates the
power of a single message: one step of 1 Wh within 20 s looks like 180 W from a device drawing
40 W.

A window starts at a message (`t_a`, `Z_a`) and closes with the first message `j` for which
`Z_j − Z_a ≥ 10·q̂` or `t_j − t_a ≥ 30 min`. Its power is `R_k = (Z_j − Z_a) / (t_j − t_a)`, and
the next window starts at `j`. A window closing on ten steps is off by about one step, 10 %, at
most.

- Every window is learned, a jump included. The quantile keeps a rare jump from raising
  `P_max`, while a lasting change of the load is learned within a few windows.
- A falling reading (`d_i < 0`: a reset, or messages processed out of order) is neither tested
  nor learned. A new window starts there.
- Messages are tested once 100 windows of the last 7 days are known and learning has lasted
  7 days. The windows alone are not enough: a meter read once a minute closes a window with
  every message and knows 100 of them after two hours, all of one load. Such a meter, having
  lost its state on a Sunday, reported the start of work on Monday as five big jumps.
- Learning starts with the first closed window, and again with the first one after all others
  left the horizon.

### Constants

In `pkg/handler/big_jump.go`. They were chosen with the simulation described below, not
calibrated on real data.

| Constant | Value | Meaning |
|---|---|---|
| `bigJumpWindowSteps` | 10 | a window closes after this many steps, which bounds its rounding error to about 1/10 |
| `bigJumpMaxWindow` | 30 min | a window also closes after this time, for meters that count slowly. Also the longest time a repeated value counts |
| `bigJumpHorizon` | 7 days | older windows are forgotten |
| `bigJumpQuantile` | 0.99 | quantile of the window powers |
| `bigJumpPowerFactor` | 1.5 | `P_max` is this factor times the quantile |
| `bigJumpAllowanceSteps` | 2 | rounding allowance in steps |
| `bigJumpMinWindows` | 100 | learning phase, in windows within the horizon |
| `bigJumpMinSteps` | 20 | hours with an increment after a repeated value before `S_max` applies |
| `bigJumpMinLearning` | 7 days | learning phase, in time since learning started, so that working days and weekend are both seen |
| `bigJumpMaxWindows` | 5000 | most windows stored per meter |
| `bigJumpTolerance` | 1e-9 | relative difference below which two readings count as equal, so float noise does not shrink `q̂` |

### State

Per handler, device and service, the handler store keeps
`handlerstore_<handler>_<device>_<service>_state`, read and written for every message, and
`…_windows`, read and written when a window closes, and `…_steps`, the increments behind `S_max`,
read and written at most when an hour has a new largest one. The handler name is part of the key because
the consumption and the feed-in handler read different registers of the same service. If the
state is lost, the meter goes through the learning phase again. A state without the start of
learning (`since`), written before that field existed, takes it from the oldest window still
stored. A state without the time of the last change (`change_time`) is tested with `Δt_i` alone for
one message. Keys starting with `handlerstore_big_jump_<device>` were shared by all big_jump handlers and are no longer read,
nor are `…_mean`, `…_stddev` and `…_num_datepoints` of the earlier test.

### Known limits

- **A load not seen in the last 7 days.** `Q99` only covers loads that occurred within the
  horizon. When a meter first draws far more than before, the first messages can be reported.
  In the simulation with loads of 200 and 2000 W, every false alarm fell into the first two days,
  when the high load occurred for the first time.
- **Short peaks.** At low load a window spans 15 minutes or more, so a short high load, such as
  a kettle on an otherwise quiet plug, can exceed `P_max`. Without further information, for
  example the reported momentary power, this cannot be told apart from a meter error.
- **A jump after a standstill.** After a repeated value a larger increment is allowed than between
  two changing messages, so a small jump right after a standstill is not seen. On a feed-in
  register with `P_max` at 160 kWh/h the smallest visible jump rose from about 2 to 15 kWh (median
  over two days), on heat meters read every 2 hours to two to four times the earlier one.
  On a simulated plug switching between 5 and 2000 W, 12 instead of 24 of 25 jumps of +0.05 kWh
  were found, and still all of +0.5 kWh.
- **Late or bundled delivery.** When messages are held back and arrive together, `Δt_i` is
  shorter than the time the meter counted. A receive time off by `V` seconds hides up to
  `P_max · V`, and at the moment of the message that cannot be told apart from a jump of that
  size. Without device timestamps the question is ill-posed. At low load this does not matter
  (40 W for 4 s is 0.04 Wh). At 2000 W, simulated bundles of up to 60 s every 30 minutes caused
  about 4 false alarms per day. Bundles of several minutes also shorten the windows, inflate
  `P_max` and make the test blind at high load.
- **Shorter memory under the storage bound.** A meter that closes a window more often than
  every 2 minutes (7 days / 5000) remembers less than 7 days, for example about 2.3 days at
  2000 W with a message every 40 s, each of which closes a window.

### The simulation

Four load profiles, each with 5 runs of 14 days: the load switches between a base and a high
level every 0.5 to 4 hours, the counter is rounded down to 1 Wh, messages come every 20 to 60 s
while the load fluctuates and otherwise only every TelePeriod (Tasmota's periodic report). Each
run carries 5 injected jumps of +0.05 kWh and 5 of +0.5 kWh. The simulation is not part of this
repository.

| Profile | False alarms per day | +0.05 kWh found | +0.5 kWh found |
|---|---|---|---|
| 40/95 W, TelePeriod 300 s | 0 | 25 of 25 | 25 of 25 |
| 40/95 W, TelePeriod 3600 s | 0 | 24 of 25 | 25 of 25 |
| 200/2000 W, TelePeriod 300 s | 0.14 | 23 of 25 | 25 of 25 |
| 5/2000 W, TelePeriod 300 s | 0 | 23 of 25 | 25 of 25 |

The earlier test raised 2.2 to 13.7 false alarms per day on the same profiles. The
implementation was checked with 20 further simulated weeks per profile: no false alarm at 40 W,
95 W and 40/95 W; 39 in 140 days at 200/2000 W, the first of each week within its first two
days.

### Rejected alternatives

| Alternative | Why not |
|---|---|
| The earlier test: `d_i > mean + 5·std` of all increments ≠ 0 | It ignores `Δt_i`, so a message that came late after a quiet period exceeded the threshold: 2.2 to 13.7 false alarms per day. Negative increments entered the statistics, and after a reset the test stayed blind |
| The earlier test plus a minimum jump of 10 steps | Fixes only the reporting pattern it is tuned to: no false alarms with TelePeriod 300 s, but 2.2 per day with 3600 s and 13.7 at 200/2000 W |
| Rate since the last change of the reading, with mean + 5·std | Rounding noise of `q/Δt` dominates: 0.1 to 2.6 false alarms per day, +0.05 kWh found 3 to 19 of 25 |
| Not learning windows that contain an alarm | A lasting change of the load is never learned and stays in alarm: up to 317 false alarms per day |
| `P_max = mean + 5·std` of the window powers, over all time or the last 7 days | A real jump inflates `std` and blinds the test: +0.05 kWh found 9 to 23 of 25, against 23 to 25 with the quantile. Forgetting after 7 days limits how long a jump weighs, not how much |
| Window powers capped at the threshold before learning | 4.3 false alarms per day at 200/2000 W |
| `Q95` instead of `Q99`, or factor 2 instead of 1.5 | `Q95`: 0.61 false alarms per day at 200/2000 W. Factor 2: +0.05 kWh found only 15 to 16 of 25 at high load |
| Windows lasting at least 5 minutes, to store fewer | A new high load is learned more slowly: 0.83 instead of 0.14 false alarms per day at 200/2000 W |
| Allowance from the delivery delay measured with device timestamps | This service gets no device timestamp in general, and a delay measured on one device type does not carry over to others |
| Testing a bundled message against the message before the bundle | Halves the false alarms from bundled delivery only, 4.1 to 2.3 per day at 2000 W: the first punctual message after a late one is compressed too and cannot be recognized as part of a bundle |
| Allowance learned per meter, as a quantile of `d_i − P_max · Δt_i` | Reduces those false alarms to 0.8 per day, but finds +0.05 kWh only 16 instead of 23 of 25 and starts testing later |

## jump_back

A falling reading is reported only once the next reading confirms it. For the last three
readings `a, b, c`, oldest first, the handler reports if `b < a` and `c < a`.

- A reading processed out of order, such as 7.446, 7.445, 7.447, is followed by one at or above
  the level before the drop: not reported.
- After a reset, such as 33.498, 0, 0.001, the meter stays below that level: reported, one
  message later than with a comparison of two readings.

Rejected: sorting the readings by receive time. Two readings that were processed in swapped
order had arrived 44 ms apart, and where the order flips is not known, so it is unclear whether
the receive time would even show the right order.

A reading received at or before the newest reading in the buffer is skipped by jump_back, equal
times included. A device that reconnects flushes its backlog within the same millisecond, partly
in descending order, such as 102565.8, .7, .6, .5, .4, which would otherwise look like a
confirmed drop. Readings whose receive times increase in processing order are compared as
before. Other handlers take every reading.

- The receive time of the newest reading is stored next to the buffer as
  `{jump_back_…_<device>_<service>}_newest_time`, unix nanoseconds as a decimal string, written in
  one transaction with the reading. A buffer without it, or with an unreadable one, takes the next
  reading.
- A receive time after now is taken as now, so a producer clock running ahead cannot hide later
  readings. A message without a usable time is neither checked nor recorded.
- The reset after a meter swap keeps the newest reading, and the stored time is still its time.

## zero_reading

A meter that reports zero all the time still sends messages, so neither big_jump nor jump_back
sees it. The handler reports if the buffer holds at least two readings and all of them are
exactly zero. The description contains no numbers, so the notifier's deduplication keeps working
while the condition lasts.

A cumulative meter that has ever counted carries a value above zero. A constant zero therefore
means the reading path never delivered a count, which is a defect whether or not anything is
being consumed at the moment.

- **At least two readings.** A single reading is trivially zero. Reporting it would flag every
  newly commissioned meter on its first message.
- **A missing reading** (`null`) is not treated as zero, because the cast turns it into 0.

### Why there is no detector for a frozen counter

The obvious companion would report a counter whose value does not change. It is not built, and
that is deliberate.

On a cumulative counter a defect and an idle period produce the same signal: the value stays
put. Which of the two it is depends on context the handler does not have. A heat meter counts
nothing from spring to autumn, a gas meter counts nothing at night in a building that heats
with gas, a water meter counts nothing between shifts. Those are not edge cases, they are the
normal state for months at a time.

No buffer size fixes this. The buffer is the observation period, and the legitimate pause can be
longer than any buffer worth keeping in Valkey: a hundred readings cover half an hour at a
20 second interval and eight hours at 300 seconds, while a heat meter in summer stands still for
a quarter of the year. A larger buffer only postpones the false finding.

Telling the two apart needs a comparison this framework cannot express, because a handler sees
one device and one service: a meter that is flat while its siblings at the same site are
counting is suspect, a site where every meter of that medium is flat is simply out of season.

So the finding belongs to a consumer that has all the meters of a site in front of it. Note what
such a consumer does with it: it reports the flat meter either way and writes next to it what the
siblings did, so a person decides whether the standstill is a defect or the season. A handler has
nowhere to put that sentence — it can only raise the finding or swallow it, and both are wrong
here. A later detector that knows the site and can carry a qualifier could take the case back.

### Buffer size

`zeroReadingBufferSize` is 100, against 2 for big_jump and 3 for jump_back. It is not a waiting
period here, since a meter that reads zero reads zero no matter how long one watches. The length
only makes sure a single dropped or garbled value cannot raise the finding on its own. The cost
is a few kB in Valkey per device and service, and the first report comes after 100 messages.

### Known limits

- A meter installed outside the season of its medium reads zero legitimately until it first
  counts. A heat meter commissioned in June is reported until the heating starts. This is rare
  enough, and a check that the meter is wired correctly is worth making anyway.

## After a rollout

big_jump keeps what it learned. A meter whose oldest stored window is younger than 7 days
reports nothing until it is that old, and a meter that stores fewer than 7 days of windows (see
Known limits) waits until 7 days after its oldest stored window.
jump_back keeps its buffers. Their first reading after the rollout is taken without a time
check, as before.
zero_reading reports nothing until 100 messages per meter are buffered.
