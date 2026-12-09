# Meter swaps do not raise jump_back or big_jump

## Scope

Holds for the `jump_back_*` and `big_jump_*` handlers and meter swaps recorded on things in the
device-repository (v3.17 and later, `kind: "meter"`). zero_reading is not affected: a new meter
reading zero for a hundred values is a finding of its own.

**Not this** for a swap that is not recorded, or recorded later than the finding: the finding is
reported as before.

## How it works

A new meter counts from its own level. A reading below the old meter's makes jump_back fire, one
above it, or a changed transformer factor, makes big_jump fire.

1. When one of the two detectors is about to report, the service asks the device-repository
   for the things linked to the device (`GET /things?device_ids=<id>`, with the admin token the
   service uses for all its device-repository reads, so things of every owner are seen).
2. A swap is an instant at which a link of a meter thing ends and another link of the same thing
   starts. Links are half-open, `[from, until)`, so the two touch. The device may be on either
   side: the reader that stays for a replaced meter, the old or the new device of a replaced
   reader. A swap of another reader of the same meter does not count. When both links carry
   readings, the swap applies only to the services named in the readings of the device's links,
   so a device reading a gas and a water meter keeps reporting water after a gas meter swap.
   Without readings on both links the swap applies to every service of the device.
3. A swap within `METER_SWAP_WINDOW` (default `2h`) before the time of the triggering value
   explains the finding. It is not reported, an info log names the swap, and the stored values of
   the detector are cut to the newest, so the next comparison starts from the new meter's level.
4. If the lookup fails, the finding is reported and the failure logged.

Answers are cached per device for five minutes, failures for one minute, so a device-repository
that hangs delays the consumer by the five second request timeout at most once a minute per
device. The lookup only runs when a detector is about to report, never per message.

## Limits

- A real jump within the window after a swap is not reported either, on every service of the
  device when the links carry no readings.
- big_jump keeps what it learned about the old meter, such as its rounding step. A new meter
  with a coarser step can raise a big_jump until the next windows are learned.
- The window is measured from the time the platform received the value, like all detectors.
  jump_back fires on the second value after the swap, so with the default window a meter has to
  report at least about once an hour for the swap to be matched.
