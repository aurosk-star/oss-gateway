package storage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"
)

var ErrMessageDeletionRestricted = errors.New("telegram message cannot be deleted")

type telegramDriver struct {
	token   string
	chatID  string
	baseURL string
	client  *http.Client
}

type telegramResponse struct {
	OK          bool            `json:"ok"`
	Result      json.RawMessage `json:"result"`
	ErrorCode   int             `json:"error_code"`
	Description string          `json:"description"`
	Parameters  struct {
		RetryAfter int `json:"retry_after"`
	} `json:"parameters"`
}

type telegramRateLimit struct{ delay time.Duration }

func (e telegramRateLimit) Error() string { return "telegram API rate limit exceeded" }

type telegramMessage struct {
	MessageID int `json:"message_id"`
	Chat      struct {
		ID int64 `json:"id"`
	} `json:"chat"`
	Document struct {
		FileID   string `json:"file_id"`
		FileSize int64  `json:"file_size"`
		MimeType string `json:"mime_type"`
		FileName string `json:"file_name"`
	} `json:"document"`
}

type telegramFile struct {
	FileID   string `json:"file_id"`
	FileSize int64  `json:"file_size"`
	FilePath string `json:"file_path"`
}

func NewTelegram(cfg Config) (Driver, error) {
	return newTelegram(cfg, &http.Client{Timeout: 30 * time.Second})
}

func newTelegram(cfg Config, client *http.Client) (Driver, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	baseURL := strings.TrimRight(cfg.Endpoint, "/")
	if baseURL == "" {
		baseURL = "https://api.telegram.org"
	} else if err := ValidateEndpoint(baseURL); err != nil {
		return nil, err
	}
	return &telegramDriver{
		token:   cfg.Token,
		chatID:  cfg.ChatID,
		baseURL: baseURL,
		client:  client,
	}, nil
}

func (d *telegramDriver) apiURL(method string) string {
	return d.baseURL + "/bot" + url.PathEscape(d.token) + "/" + method
}

func (d *telegramDriver) Put(ctx context.Context, ref Ref, r io.Reader, o PutOptions) (Info, error) {
	key, err := ValidateKey(ref.Key)
	if err != nil {
		return Info{}, err
	}
	if o.Size < 0 {
		return Info{}, fmt.Errorf("invalid object size")
	}
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	if err := form.WriteField("chat_id", d.chatID); err != nil {
		return Info{}, err
	}
	filename := o.FileName
	if filename == "" {
		filename = path.Base(key)
	}
	part, err := form.CreateFormFile("document", filename)
	if err != nil {
		return Info{}, err
	}
	count := &countingReader{reader: io.LimitReader(r, o.Size+1)}
	if _, err := io.Copy(part, contextReader{ctx: ctx, r: count}); err != nil {
		return Info{}, err
	}
	if count.n != o.Size {
		return Info{}, io.ErrShortWrite
	}
	if err := form.Close(); err != nil {
		return Info{}, err
	}
	var result telegramMessage
	contentType := form.FormDataContentType()
	err = d.call(ctx, "sendDocument", bytes.NewReader(body.Bytes()), contentType, &result)
	var limit telegramRateLimit
	if errors.As(err, &limit) {
		// A flood control response explicitly rejects the upload. A transport
		// error can leave a message behind, so only retry the former.
		timer := time.NewTimer(limit.delay)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return Info{}, ctx.Err()
		case <-timer.C:
		}
		err = d.call(ctx, "sendDocument", bytes.NewReader(body.Bytes()), contentType, &result)
	}
	if err != nil {
		return Info{}, err
	}
	if result.Document.FileID == "" || result.MessageID <= 0 {
		return Info{}, errors.New("telegram response did not contain document metadata")
	}
	chatID := d.chatID
	if result.Chat.ID != 0 {
		chatID = strconv.FormatInt(result.Chat.ID, 10)
	}
	metadata := map[string]string{
		"file_id":    result.Document.FileID,
		"message_id": strconv.Itoa(result.MessageID),
		"chat_id":    chatID,
	}
	return Info{Size: count.n, ContentType: result.Document.MimeType, Metadata: metadata}, nil
}

func (d *telegramDriver) Get(ctx context.Context, ref Ref) (io.ReadCloser, error) {
	fileID, _, _, err := d.metadata(ref)
	if err != nil {
		return nil, err
	}
	file, err := d.getFile(ctx, fileID)
	if err != nil {
		return nil, err
	}
	if file.FilePath == "" {
		return nil, ErrNotFound
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, d.baseURL+"/file/bot"+url.PathEscape(d.token)+"/"+strings.TrimLeft(file.FilePath, "/"), nil)
	if err != nil {
		return nil, err
	}
	response, err := d.client.Do(request)
	if err != nil {
		return nil, errors.New("telegram download request failed")
	}
	if response.StatusCode == http.StatusNotFound {
		response.Body.Close()
		return nil, ErrNotFound
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		response.Body.Close()
		return nil, fmt.Errorf("telegram download failed with status %d", response.StatusCode)
	}
	return response.Body, nil
}

func (d *telegramDriver) Stat(ctx context.Context, ref Ref) (Info, error) {
	fileID, _, _, err := d.metadata(ref)
	if err != nil {
		return Info{}, err
	}
	file, err := d.getFile(ctx, fileID)
	if err != nil {
		return Info{}, err
	}
	return Info{Size: file.FileSize, Metadata: map[string]string{"file_id": file.FileID}}, nil
}

func (d *telegramDriver) RequiresDeleteMetadata() bool { return true }

func (d *telegramDriver) Delete(ctx context.Context, ref Ref) error {
	_, messageID, chatID, err := d.metadata(ref)
	if err != nil {
		return err
	}
	var result bool
	body, err := json.Marshal(map[string]any{"chat_id": chatID, "message_id": messageID})
	if err != nil {
		return err
	}
	if err := d.call(ctx, "deleteMessage", bytes.NewReader(body), "application/json", &result); err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil
		}
		return err
	}
	return nil
}

func (d *telegramDriver) Probe(ctx context.Context) error {
	if err := d.call(ctx, "getMe", nil, "", nil); err != nil {
		return err
	}
	body, err := json.Marshal(map[string]string{"chat_id": d.chatID})
	if err != nil {
		return err
	}
	return d.call(ctx, "getChat", bytes.NewReader(body), "application/json", nil)
}

func (d *telegramDriver) metadata(ref Ref) (fileID string, messageID int, chatID string, err error) {
	fileID = firstMetadata(ref.Metadata, "file_id", "tg_file_id")
	messageRaw := firstMetadata(ref.Metadata, "message_id", "tg_message_id")
	chatID = firstMetadata(ref.Metadata, "chat_id")
	if chatID == "" {
		chatID = d.chatID
	}
	if fileID == "" {
		return "", 0, "", ErrNotFound
	}
	messageID, err = strconv.Atoi(messageRaw)
	if err != nil || messageID <= 0 {
		return "", 0, "", fmt.Errorf("telegram object message metadata is invalid")
	}
	if chatID == "" {
		return "", 0, "", fmt.Errorf("telegram chat id is missing")
	}
	return fileID, messageID, chatID, nil
}

func firstMetadata(metadata map[string]string, keys ...string) string {
	for _, key := range keys {
		if value := strings.TrimSpace(metadata[key]); value != "" {
			return value
		}
	}
	return ""
}

func (d *telegramDriver) getFile(ctx context.Context, fileID string) (telegramFile, error) {
	body, err := json.Marshal(map[string]string{"file_id": fileID})
	if err != nil {
		return telegramFile{}, err
	}
	var result telegramFile
	if err := d.call(ctx, "getFile", bytes.NewReader(body), "application/json", &result); err != nil {
		return telegramFile{}, err
	}
	return result, nil
}

func (d *telegramDriver) call(ctx context.Context, method string, body io.Reader, contentType string, result any) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, d.apiURL(method), body)
	if err != nil {
		return err
	}
	if contentType != "" {
		request.Header.Set("Content-Type", contentType)
	}
	response, err := d.client.Do(request)
	if err != nil {
		return errors.New("telegram API request failed")
	}
	defer response.Body.Close()
	var envelope telegramResponse
	if err := json.NewDecoder(response.Body).Decode(&envelope); err != nil {
		return err
	}
	if !envelope.OK {
		if envelope.ErrorCode == http.StatusTooManyRequests && envelope.Parameters.RetryAfter > 0 && envelope.Parameters.RetryAfter <= 30 {
			return telegramRateLimit{delay: time.Duration(envelope.Parameters.RetryAfter) * time.Second}
		}
		if response.StatusCode == http.StatusNotFound || envelope.ErrorCode == http.StatusNotFound {
			return ErrNotFound
		}
		if method == "deleteMessage" && envelope.ErrorCode == http.StatusBadRequest &&
			strings.EqualFold(envelope.Description, "Bad Request: message to delete not found") {
			return ErrNotFound
		}
		if method == "deleteMessage" && envelope.ErrorCode == http.StatusBadRequest &&
			strings.EqualFold(envelope.Description, "Bad Request: message can't be deleted") {
			return ErrMessageDeletionRestricted
		}
		return fmt.Errorf("telegram API error %d: %s", envelope.ErrorCode, envelope.Description)
	}
	if result == nil || len(envelope.Result) == 0 {
		return nil
	}
	if err := json.Unmarshal(envelope.Result, result); err != nil {
		return err
	}
	return nil
}

var _ Driver = (*telegramDriver)(nil)
