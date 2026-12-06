package main

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"time"
)

func enrollmentSecret(code string) ([]byte, error) {
	code = strings.ToLower(strings.Join(strings.Fields(code), ""))
	code = strings.ReplaceAll(code, "-", "")
	decoded, err := hex.DecodeString(code)
	if err != nil || len(decoded) != 16 {
		return nil, errors.New("Вставьте целиком одноразовый код с Raspberry Pi.")
	}
	sum := sha256.Sum256([]byte("atv-enroll-v1:" + code))
	return sum[:], nil
}

func saveBridgeKey(path string, key []byte) error {
	if len(key) != 32 {
		return errors.New("Некорректный ключ службы.")
	}
	f, err := os.CreateTemp(".", ".bridge-key-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.WriteString(hex.EncodeToString(key) + "\n"); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), path)
}

func enrollBridge(ctx context.Context, ip, code string) error {
	if !local(ip) {
		return errors.New("Сначала сохраните локальный IPv4 Raspberry Pi.")
	}
	secret, err := enrollmentSecret(code)
	if err != nil {
		return err
	}
	var random [16]byte
	if _, err = rand.Read(random[:]); err != nil {
		return err
	}
	nonce := hex.EncodeToString(random[:])
	body, _ := json.Marshal(obj{"nonce": nonce, "proof": sign(secret, []byte("request:"+nonce))})
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "POST", "http://"+net.JoinHostPort(ip, "19844")+"/v1/enroll", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	r, err := client.Do(req)
	if err != nil {
		return errors.New("Нет связи со службой на Raspberry Pi. Проверьте IP и установку моста.")
	}
	defer r.Body.Close()
	if r.StatusCode == http.StatusNotFound {
		return errors.New("Обновите службу Raspberry Pi установщиком из нового ZIP плагина.")
	}
	if r.StatusCode != http.StatusOK {
		return errors.New("Код не принят. Получите новый код на Raspberry Pi и проверьте указанный в нём IP колонки.")
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 4097))
	if err != nil || len(raw) > 4096 {
		return errors.New("Некорректный ответ службы.")
	}
	var reply struct {
		IV     string `json:"iv"`
		Sealed string `json:"sealed"`
	}
	if json.Unmarshal(raw, &reply) != nil {
		return errors.New("Некорректный ответ службы.")
	}
	iv, e1 := hex.DecodeString(reply.IV)
	sealed, e2 := hex.DecodeString(reply.Sealed)
	block, _ := aes.NewCipher(secret)
	aead, _ := cipher.NewGCM(block)
	if e1 != nil || e2 != nil || len(iv) != aead.NonceSize() || len(sealed) != 32+aead.Overhead() {
		return errors.New("Ответ службы не подтверждён.")
	}
	key, err := aead.Open(nil, iv, sealed, []byte("reply:"+nonce))
	if err != nil {
		return errors.New("Ответ службы не подтверждён. Получите новый код.")
	}
	if err = saveBridgeKey("bridge.key", key); err != nil {
		return errors.New("Не удалось сохранить ключ. Проверьте свободное место и получите новый код.")
	}
	return nil
}
