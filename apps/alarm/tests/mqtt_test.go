package alarm_test

import (
	"encoding/json"
	"net"
	"strings"
	"testing"
	"time"

	"appdgo"
	"github.com/eclipse/paho.mqtt.golang/packets"
)

func TestAlarmPublishesDayAndNightArmedStates(t *testing.T) {
	for _, policy := range []struct {
		name, mode string
		hour       int
	}{
		{"day", "Armed_day", 8},
		{"night", "Armed_night", 1},
	} {
		t.Run(policy.name, func(t *testing.T) {
			port, updates := alarmMQTTBroker(t)
			h := newScenario(t, date(t, policy.hour, 0, 0), nil)
			id, err := h.Runtime.SaveMQTTSettings(t.Context(), appdgo.MQTTSettingsInput{Host: "127.0.0.1", Port: port, Enabled: true})
			if err != nil {
				t.Fatal(err)
			}
			waitCompleted(t, h.Runtime, id)
			states := map[string]string{}
			await := func(day, night string) {
				t.Helper()
				timeout := time.NewTimer(3 * time.Second)
				defer timeout.Stop()
				for states["day_armed"] != day || states["night_armed"] != night {
					select {
					case message := <-updates:
						var payload struct{ State string }
						if err := json.Unmarshal(message.Payload, &payload); err != nil {
							t.Fatal(err)
						}
						path := strings.Split(message.TopicName, "/")
						states[path[len(path)-2]] = payload.State
					case <-timeout.C:
						t.Fatalf("expected day=%s night=%s; received %v", day, night, states)
					}
				}
			}
			await("off", "off")
			if policy.name == "day" {
				h.leave()
			} else {
				h.Advance(30*time.Minute+200*time.Millisecond, true)
			}
			h.expect(t, policy.mode, "idle", 0)
			h.Advance(3*time.Second, true)
			if policy.name == "day" {
				await("on", "off")
			} else {
				await("off", "on")
			}
			h.pressMask(t)
			h.Advance(3*time.Second, true)
			await("off", "off")
		})
	}
}

func alarmMQTTBroker(t *testing.T) (int, <-chan *packets.PublishPacket) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	updates := make(chan *packets.PublishPacket, 32)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		for {
			packet, err := packets.ReadPacket(conn)
			if err != nil {
				return
			}
			var reply packets.ControlPacket
			switch p := packet.(type) {
			case *packets.ConnectPacket:
				reply = packets.NewControlPacket(packets.Connack)
			case *packets.SubscribePacket:
				ack := packets.NewControlPacket(packets.Suback).(*packets.SubackPacket)
				ack.MessageID, ack.ReturnCodes = p.MessageID, p.Qoss
				reply = ack
			case *packets.PublishPacket:
				if strings.HasSuffix(p.TopicName, "/day_armed/state") || strings.HasSuffix(p.TopicName, "/night_armed/state") {
					updates <- p
				}
				if p.Qos == 1 {
					ack := packets.NewControlPacket(packets.Puback).(*packets.PubackPacket)
					ack.MessageID = p.MessageID
					reply = ack
				}
			case *packets.PingreqPacket:
				reply = packets.NewControlPacket(packets.Pingresp)
			case *packets.DisconnectPacket:
				return
			}
			if reply != nil && reply.Write(conn) != nil {
				return
			}
		}
	}()
	return listener.Addr().(*net.TCPAddr).Port, updates
}
