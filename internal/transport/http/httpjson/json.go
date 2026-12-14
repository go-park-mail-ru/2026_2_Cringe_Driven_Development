// Package httpjson кодирует JSON-тела ручных HTTP-обработчиков.
package httpjson

import (
	"encoding/json"
	"io"

	"github.com/mailru/easyjson"
)

// Object хранит поля HTTP-ответов с динамической формой.
//
//easyjson:json
type Object map[string]any

// Fields сохраняет JSON-поля без преобразования чисел и вложенных значений.
//
//easyjson:json
type Fields map[string]json.RawMessage

// Marshaler объединяет кодек easyjson и JSON-интерфейс потокового энкодера.
type Marshaler interface {
	easyjson.Marshaler
	json.Marshaler
}

// Encode записывает DTO через его JSON-метод и экранирует вложенный JSON.
func Encode(w io.Writer, body Marshaler) error {
	return json.NewEncoder(w).Encode(body)
}
