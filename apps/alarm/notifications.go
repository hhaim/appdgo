package alarm

import (
	"appdgo"
	"crypto/rand"
	"errors"
	"net/http"
	"strings"
)

type notificationSettings struct {
	L1       bool `json:"l1"`
	L2       bool `json:"l2"`
	L3       bool `json:"l3"`
	Telegram bool `json:"telegram"`
	PageFire bool `json:"pagefire"`
}

func (a *alarmApp) notifySettings() notificationSettings {
	if a.cfg.Notifications != nil {
		return *a.cfg.Notifications
	}
	return notificationSettings{L1: true, L2: true, L3: true, PageFire: true}
}

func (a *alarmApp) routeInfo(c *appdgo.AppContext, event appdgo.PageFireEvent) {
	prefs := a.notifySettings()
	if prefs.Telegram {
		_, _ = a.telegram(c, event.Summary+"\n"+event.Details)
	}
	if prefs.PageFire {
		_, _ = a.pageFire(c, event, nil)
	}
}

// The notify entity inherits the bot's parse mode. Use literal punctuation
// that renders as text in both Telegram Markdown variants without escapes.
var telegramText = strings.NewReplacer(
	"Armed_day", "Armed Day", "Armed_night", "Armed Night",
	"\\", "＼", "_", "＿", "*", "∗", "[", "［", "]", "］", "(", "（", ")", "）",
	"~", "～", "`", "｀", "<", "‹", ">", "›", "&", "＆", "#", "＃", "+", "＋",
	"-", "−", "=", "＝", "|", "｜", "{", "｛", "}", "｝", ".", "．", "!", "！",
)

func (a *alarmApp) telegram(c *appdgo.AppContext, message string) (appdgo.OperationHandle, error) {
	if a.cfg.Policy.TelegramNotifyEntity == "" {
		return "", errors.New("configure policy.telegram_notify_entity first")
	}
	id, err := c.CallService(appdgo.ServiceCall{
		Domain: "notify", Service: "send_message",
		Target: map[string]any{"entity_id": a.cfg.Policy.TelegramNotifyEntity},
		Data:   map[string]any{"message": telegramText.Replace(message)},
	}, func(c *appdgo.AppContext, result appdgo.OperationResult) {
		if result.Status == "acknowledged" {
			c.Log("alarm Telegram notification acknowledged by Home Assistant")
			return
		}
		a.fail(c, "alarm Telegram notification", operationError(result))
	})
	if err != nil {
		a.fail(c, "alarm Telegram notification", err)
	}
	return id, err
}

func (a *alarmApp) testNotification(c *appdgo.AppContext, request appdgo.AppRequest) (appdgo.AppResponse, error) {
	if request.Method != http.MethodPost {
		return appdgo.JSONResponse(http.StatusMethodNotAllowed, map[string]string{"error": "use POST"})
	}
	if a.isArmed() {
		return appdgo.JSONResponse(http.StatusConflict, map[string]string{"error": "disarm the alarm before sending a test notification"})
	}
	const summary = "AppDGo alarm test notification"
	var id appdgo.OperationHandle
	var err error
	switch request.Path {
	case "test-notification/telegram":
		id, err = a.telegram(c, summary+"\nAlarm armed (Armed_day). Sample only.")
	case "test-notification/pagefire":
		id, err = a.pageFire(c, appdgo.PageFireEvent{
			EventID: rand.Text(), IncidentKey: "alarm-notification-test", Event: "info", Severity: "low", Summary: summary,
		}, nil)
	}
	if err != nil {
		return appdgo.JSONResponse(http.StatusUnprocessableEntity, map[string]string{"error": err.Error()})
	}
	return appdgo.JSONResponse(http.StatusAccepted, map[string]appdgo.OperationHandle{"operation_id": id})
}
