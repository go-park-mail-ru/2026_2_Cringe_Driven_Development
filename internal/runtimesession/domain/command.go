package domain

import (
	"bytes"
	"encoding/json"
	"math"
	"unicode/utf8"
)

// maxCommandSourceBytes ограничивает исходник, передаваемый runtime-agent.
const maxCommandSourceBytes = 1 << 20

// CommandPayload проверяет ограничения команды и кодирует UTF-8 JSON без лишнего HTML-экранирования,
// сохраняя лимит тела агента.
func CommandPayload(c Command) ([]byte, error) {
	if len(c.Code) > maxCommandSourceBytes || !utf8.ValidString(c.Code) || math.IsNaN(c.TimeoutSeconds) || math.IsInf(c.TimeoutSeconds, 0) || c.TimeoutSeconds < 1 || c.TimeoutSeconds > 86400 {
		return nil, ErrInvalid
	}
	var b bytes.Buffer
	encoder := json.NewEncoder(&b)
	encoder.SetEscapeHTML(false)
	if e := encoder.Encode(c); e != nil {
		return nil, ErrInvalid
	}
	// JSON-экранирование может занять до шести байт на байт исходника.
	if b.Len() > 6*maxCommandSourceBytes+512*1024 {
		return nil, ErrInvalid
	}
	return b.Bytes(), nil
}
