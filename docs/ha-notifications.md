# HA notifications spoken by the stations

The hub publishes to HA (MQTT discovery) a `notify` entity for each station and one for all of
them:

| Entity | Topic | What |
|---|---|---|
| `notify.cheshire_<room>` («Сказать», on the station's device; `<room>` is the room from `CHESHIRE_STATIONS`, e.g. `notify.cheshire_bedroom`) | `cheshire/<node>/notify` | speak on this station |
| `notify.cheshire_all` («Сказать на всех станциях», device «Cheshire») | `cheshire/hub/notify` | speak on every connected station |

`notify.send_message` sends the text as is: it plays after the notification chime. Through
`mqtt.publish` to the same topics you can send JSON:

```json
{"message": "Выключить свет в коридоре?", "title": "", "chime": true, "expect_reply": true}
```

`chime: false` means no chime before the text; `expect_reply: true` means after the phrase the
station listens for an answer without the wake word, and the answer goes to the agent together with
the question ("да" → the agent turns the light off). A station in do-not-disturb does not speak a
notification (alarms and timers it does speak). The outcome is
`cheshire_hub_notifications_total{outcome=spoken|dnd|failed|offline}`.

The same without MQTT is `HubService/Announce` (`chime`, `expect_reply`), see
`proto/cheshire/hub/v1/hub.proto`.

## HA package (example)

`packages/cheshire_notify.yaml` in the HA configuration. Put in your own doorbell and washing
machine plug entities.

```yaml
# Notifications spoken by the Cheshire stations: doorbell and end of the wash.
automation:
  - id: cheshire_doorbell
    alias: "Cheshire: doorbell"
    mode: single
    max_exceeded: silent
    trigger:
      - platform: state
        entity_id: binary_sensor.doorbell          # doorbell button
        to: "on"
    action:
      - action: notify.send_message
        target:
          entity_id: notify.cheshire_all
        data:
          message: "Звонят в дверь."
      - delay: "00:00:20"                          # not more than once in 20 seconds

  - id: cheshire_washer_done
    alias: "Cheshire: washing finished"
    mode: single
    trigger:
      - platform: numeric_state
        entity_id: sensor.washer_plug_power         # power of the washing machine plug, W
        below: 3
        for: "00:03:00"
    condition:
      - condition: template                         # it really was washing before
        value_template: "{{ trigger.from_state is not none and trigger.from_state.state | float(0) > 3 }}"
    action:
      - action: notify.send_message
        target:
          entity_id: notify.cheshire_all
        data:
          message: "Стиральная машина закончила стирку."

  - id: cheshire_hall_light_left_on
    alias: "Cheshire: hall light on at night"
    trigger:
      - platform: time
        at: "00:30:00"
    condition:
      - condition: state
        entity_id: light.hall
        state: "on"
    action:
      # A question with an answer: "да" goes to the agent together with the question.
      - action: mqtt.publish
        data:
          topic: cheshire/hub/notify
          payload: >-
            {"message": "Свет в коридоре ещё горит. Выключить?", "expect_reply": true}
```

Check the entity_id after the hub first connects: Settings → Devices → Cheshire and the station's
device, entity «Сказать». If HA already knew the entity under another name, `default_entity_id`
will not rename it: rename it by hand or adjust the package.
