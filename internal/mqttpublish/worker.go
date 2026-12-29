// Package mqttpublish owns MQTT connections and retained Home Assistant messages.
package mqttpublish

import (
	"context"
	"crypto/tls"
	"errors"
	"time"

	"appdgo/internal/model"
	mqtt "github.com/eclipse/paho.mqtt.golang"
)

const retryInterval = 3 * time.Second
const operationTimeout = 5 * time.Second

type Status struct {
	Phase           string    `json:"phase"`
	AppliedRevision int64     `json:"applied_revision"`
	Error           string    `json:"error,omitempty"`
	LastSync        time.Time `json:"last_sync,omitzero"`
}

func clientOptions(s model.MQTTSettings, id string) *mqtt.ClientOptions {
	options := mqtt.NewClientOptions().AddBroker(s.BrokerURL()).SetClientID(id).
		SetUsername(s.Username).SetPassword(s.Password).SetCleanSession(true).
		SetAutoReconnect(false).SetConnectRetry(false).SetConnectTimeout(operationTimeout).
		SetWriteTimeout(operationTimeout).SetKeepAlive(20 * time.Second).SetPingTimeout(5 * time.Second)
	if s.TLS {
		options.SetTLSConfig(&tls.Config{ServerName: s.Host, MinVersion: tls.VersionTLS12})
	}
	return options
}

func await(ctx context.Context, token mqtt.Token) error {
	timer := time.NewTimer(operationTimeout)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return errors.New("MQTT operation timed out")
	case <-token.Done():
		return token.Error()
	}
}

func Probe(ctx context.Context, s model.MQTTSettings, id string) error {
	client := mqtt.NewClient(clientOptions(s, id))
	token := client.Connect()
	if err := await(ctx, token); err != nil {
		closeAfterConnect(client, token)
		return errors.New("MQTT connection failed; check broker address, TLS and credentials")
	}
	client.Disconnect(0)
	return nil
}

func closeAfterConnect(client mqtt.Client, token mqtt.Token) {
	// An interrupted wait can return before the client's connect goroutine.
	select {
	case <-token.Done():
		client.Disconnect(0)
	default:
		go func() {
			<-token.Done()
			client.Disconnect(0)
		}()
	}
}

type Worker struct {
	Updates <-chan Snapshot
	Status  chan<- Status
	Command func(Command)

	settings model.MQTTSettings
	status   Status
	client   mqtt.Client
	known    map[string]Definition
	sent     map[string]string
	commands map[string]uint64
}

func (w *Worker) Run(ctx context.Context) {
	defer w.disconnect()
	w.known = map[string]Definition{}
	force := make(chan struct{}, 1)
	lost := make(chan struct{}, 1)
	timer := time.NewTimer(retryInterval)
	timer.Stop()
	defer timer.Stop()
	var retry <-chan time.Time
	var snapshot Snapshot
	full := true
	for {
		select {
		case <-ctx.Done():
			return
		case update := <-w.Updates:
			previous := snapshot.Settings
			snapshot = update
			if retry != nil && snapshot.Settings == previous {
				continue
			}
		case <-force:
			full = true
		case <-lost:
			full = true
		case <-retry:
		}
		timer.Stop()
		retry = nil
		select {
		case snapshot = <-w.Updates:
		default:
		}
		if err := w.sync(ctx, snapshot, full, force, lost); err != nil {
			w.disconnect()
			w.report(ctx, "reconnecting", err.Error())
			timer.Reset(retryInterval)
			retry = timer.C
			full = true
		} else {
			full = false
		}
	}
}

func (w *Worker) report(ctx context.Context, phase, problem string) {
	w.status.Phase, w.status.Error = phase, problem
	select {
	case w.Status <- w.status:
	case <-ctx.Done():
	}
}

func (w *Worker) disconnect() {
	if w.client == nil {
		return
	}
	if w.client.IsConnectionOpen() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		_ = await(ctx, w.client.Publish(publisherTopic(w.settings)+"/status", 1, true, "offline"))
		cancel()
	}
	w.client.Disconnect(0)
	w.client = nil
}

func pulse(signal chan<- struct{}) {
	select {
	case signal <- struct{}{}:
	default:
	}
}

func (w *Worker) sync(ctx context.Context, snap Snapshot, full bool, force, lost chan<- struct{}) error {
	s := snap.Settings
	if s != w.settings {
		w.disconnect()
		if s.BrokerURL() != w.settings.BrokerURL() {
			w.known = map[string]Definition{}
		}
		w.settings = s
		full = true
	}
	if !s.Enabled {
		w.status.AppliedRevision = s.Revision
		w.report(ctx, "disabled", "")
		return nil
	}
	statusTopic := publisherTopic(s) + "/status"
	if w.client == nil || !w.client.IsConnectionOpen() {
		w.disconnect()
		w.report(ctx, "connecting", "")
		if err := w.connect(ctx, s, force, lost); err != nil {
			return err
		}
		w.sent = map[string]string{}
		w.commands = map[string]uint64{}
		if err := w.publish(ctx, message{statusTopic, "offline"}); err != nil {
			return err
		}
		full = true
	}
	if full {
		clear(w.sent)
	}
	if !snap.Ready {
		if err := w.publish(ctx, message{statusTopic, "offline"}); err != nil {
			return err
		}
		w.status.AppliedRevision = s.Revision
		w.report(ctx, "waiting_for_ha", "")
		return nil
	}
	if err := w.publishEntities(ctx, snap); err != nil {
		return err
	}
	if err := w.publish(ctx, message{statusTopic, "online"}); err != nil {
		return err
	}
	w.status.AppliedRevision = s.Revision
	w.status.LastSync = time.Now().UTC()
	w.report(ctx, "connected", "")
	return nil
}

func (w *Worker) connect(ctx context.Context, s model.MQTTSettings, force, lost chan<- struct{}) error {
	options := clientOptions(s, "appdgo-"+s.PublisherID).
		SetWill(publisherTopic(s)+"/status", "offline", 1, true).
		SetConnectionLostHandler(func(mqtt.Client, error) { pulse(lost) })
	client := mqtt.NewClient(options)
	token := client.Connect()
	if err := await(ctx, token); err != nil {
		closeAfterConnect(client, token)
		return errors.New("MQTT connection failed; check broker address, TLS and credentials")
	}
	w.client = client
	if err := await(ctx, client.Subscribe(s.HomeAssistantBirthTopic(), 1, func(_ mqtt.Client, m mqtt.Message) {
		if string(m.Payload()) == "online" {
			pulse(force)
		}
	})); err != nil {
		return errors.New("MQTT subscription to the Home Assistant birth topic failed")
	}
	return nil
}

func (w *Worker) publishEntities(ctx context.Context, snap Snapshot) error {
	active := make(map[string]Definition, len(snap.Entities))
	bases := make(map[string]bool, len(snap.Entities))
	for _, e := range snap.Entities {
		active[e.discoveryTopic(snap.Settings)] = e.Definition
		bases[e.base(snap.Settings)] = true
	}
	for topic, d := range w.known {
		if _, ok := active[topic]; ok {
			continue
		}
		base := d.base(snap.Settings)
		if !bases[base] {
			if err := w.clearEntity(ctx, base, topic, d); err != nil {
				return err
			}
		} else if err := w.publish(ctx, message{topic, ""}); err != nil {
			return err
		}
		delete(w.known, topic)
		delete(w.sent, topic)
	}
	for _, e := range snap.Entities {
		w.known[e.discoveryTopic(snap.Settings)] = e.Definition
		if err := w.subscribeCommands(ctx, snap.Settings, e); err != nil {
			return err
		}
		for _, m := range e.Definition.messages(snap.Settings, e) {
			if err := w.publish(ctx, m); err != nil {
				return err
			}
		}
	}
	return nil
}

func (w *Worker) clearEntity(ctx context.Context, base, discovery string, d Definition) error {
	if err := w.publish(ctx, message{base + "/status", "offline"}); err != nil {
		return err
	}
	for _, role := range d.commandRoles() {
		topic := base + "/" + role
		if err := await(ctx, w.client.Unsubscribe(topic)); err != nil {
			return errors.New("MQTT command topic cleanup failed")
		}
		delete(w.commands, topic)
	}
	topics := []string{discovery, base + "/state", base + "/attributes", base + "/status"}
	for _, role := range d.Topics {
		topics = append(topics, base+"/"+role)
	}
	for _, topic := range topics {
		if err := w.publish(ctx, message{topic, ""}); err != nil {
			return err
		}
		delete(w.sent, topic)
	}
	return nil
}

func (w *Worker) subscribeCommands(ctx context.Context, s model.MQTTSettings, e Entity) error {
	for _, role := range e.commandRoles() {
		topic := e.base(s) + "/" + role
		if w.commands[topic] == e.Generation {
			continue
		}
		command := Command{SettingsRevision: s.Revision, Owner: e.Owner, Key: e.Key, Role: role, Generation: e.Generation}
		if err := await(ctx, w.client.Subscribe(topic, 1, func(_ mqtt.Client, m mqtt.Message) {
			if !m.Retained() && len(m.Payload()) <= 4096 {
				received := command
				received.Payload = string(m.Payload())
				w.Command(received)
			}
		})); err != nil {
			return errors.New("MQTT subscription to an entity command topic failed")
		}
		w.commands[topic] = e.Generation
	}
	return nil
}

func (w *Worker) publish(ctx context.Context, m message) error {
	if previous, ok := w.sent[m.topic]; ok && previous == m.payload {
		return nil
	}
	if err := await(ctx, w.client.Publish(m.topic, 1, true, m.payload)); err != nil {
		return errors.New("MQTT publication failed; check broker connection and topic permissions")
	}
	w.sent[m.topic] = m.payload
	return nil
}
