package appdgo

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
)

func writeNotificationPart(writer *multipart.Writer, disposition, contentType string, data []byte) error {
	header := make(textproto.MIMEHeader)
	header.Set("Content-Disposition", "form-data; "+disposition)
	header.Set("Content-Type", contentType)
	part, err := writer.CreatePart(header)
	if err != nil {
		return err
	}
	_, err = part.Write(data)
	return err
}

func pageFireBody(event PageFireEvent, jpeg []byte) ([]byte, string, error) {
	body, err := json.Marshal(event)
	if err != nil || len(jpeg) == 0 {
		return body, "application/json", err
	}
	var buffer bytes.Buffer
	writer := multipart.NewWriter(&buffer)
	if err := writeNotificationPart(writer, `name="event"`, "application/json", body); err != nil {
		return nil, "", err
	}
	if err := writeNotificationPart(writer, `name="image"; filename="snapshot.jpg"`, "image/jpeg", jpeg); err != nil {
		return nil, "", err
	}
	if err := writer.Close(); err != nil {
		return nil, "", err
	}
	return buffer.Bytes(), writer.FormDataContentType(), nil
}

func limitText(text string, maxRunes int) string {
	for index := range text {
		if maxRunes == 0 {
			return text[:index]
		}
		maxRunes--
	}
	return text
}

func telegramNotificationBody(job frigateNotificationJob, photos []frigatePhoto) (method, mediaType string, body []byte, err error) {
	text := job.event.Summary
	if job.event.Details != "" {
		text += "\n" + job.event.Details
	}
	if len(photos) == 0 {
		body, err := json.Marshal(map[string]string{"chat_id": job.frigate.TelegramChat, "text": limitText(text, 2048)})
		return "sendMessage", "application/json", body, err
	}
	var buffer bytes.Buffer
	writer := multipart.NewWriter(&buffer)
	if err := writer.WriteField("chat_id", job.frigate.TelegramChat); err != nil {
		return "", "", nil, err
	}
	caption := func(i int) string {
		description := photos[i].description(job.at.Location())
		if i == 0 {
			return limitText(text, 300) + "\n" + description
		}
		return description
	}
	if len(photos) == 1 {
		method = "sendPhoto"
		if err := writer.WriteField("caption", caption(0)); err != nil {
			return "", "", nil, err
		}
		if err := writeNotificationPart(writer, `name="photo"; filename="snapshot.jpg"`, "image/jpeg", photos[0].jpeg); err != nil {
			return "", "", nil, err
		}
	} else {
		method = "sendMediaGroup"
		media := make([]map[string]string, 0, len(photos))
		for i, photo := range photos {
			name := fmt.Sprintf("photo%d", i)
			media = append(media, map[string]string{"type": "photo", "media": "attach://" + name, "caption": caption(i)})
			if err := writeNotificationPart(writer, fmt.Sprintf(`name="%s"; filename="snapshot.jpg"`, name), "image/jpeg", photo.jpeg); err != nil {
				return "", "", nil, err
			}
		}
		items, err := json.Marshal(media)
		if err != nil {
			return "", "", nil, err
		}
		if err := writer.WriteField("media", string(items)); err != nil {
			return "", "", nil, err
		}
	}
	if err := writer.Close(); err != nil {
		return "", "", nil, err
	}
	return method, writer.FormDataContentType(), buffer.Bytes(), nil
}

func sendTelegramNotification(ctx context.Context, client *http.Client, base string, job frigateNotificationJob, photos []frigatePhoto) error {
	method, mediaType, body, err := telegramNotificationBody(job, photos)
	if err != nil {
		return errors.New("could not encode Telegram notification")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/bot"+job.frigate.TelegramToken+"/"+method, bytes.NewReader(body))
	if err != nil {
		return errors.New("invalid Telegram endpoint")
	}
	req.Header.Set("Content-Type", mediaType)
	resp, err := client.Do(req)
	if err != nil {
		return errors.New("Telegram request interrupted; delivery outcome is unknown")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("Telegram rejected notification (HTTP %d)", resp.StatusCode)
	}
	var receipt struct {
		OK bool `json:"ok"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 256<<10)).Decode(&receipt); err != nil || !receipt.OK {
		return errors.New("Telegram did not confirm the notification")
	}
	return nil
}
