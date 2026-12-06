package cli

import (
	"context"
	"fmt"
)

func NewStub() SendFunc {
	var first string
	return func(_ context.Context, text string, emit Emit) error {
		if first == "" {
			first = text
		} else if text == "Что я написал сначала?" {
			return emit(fmt.Sprintf("В начале ты написал «%s».", first))
		}
		return emit(fmt.Sprintf("Ты написал «%s».", text))
	}
}
