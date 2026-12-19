package console

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

// input is the reader used by Select/Confirm; tests replace it.
var input io.Reader = os.Stdin

func Select[T any](data *T, message string) error {
	fmt.Printf("%s: ", message)
	_, err := fmt.Fscanln(input, data)
	return err
}

// isEnterErr reports whether err was caused by an empty input line
// (a bare Enter press), which Fscanln signals as "unexpected newline".
func isEnterErr(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, io.EOF) {
		return true
	}
	return err.Error() == "unexpected newline"
}

// SelectWithDefaultValue reads a value, falling back to defaultValue on
// empty input (a bare Enter).
func SelectWithDefaultValue[T any](data *T, message string, defaultValue T) error {
	msg := fmt.Sprintf("%s [%v]", message, defaultValue)

	if err := Select(data, msg); err != nil {
		if isEnterErr(err) {
			*data = defaultValue
			return nil
		}
		return err
	}

	return nil
}

func Confirm(message string, defaultAnswer bool) bool {
	var text string

	selector := "[y/N]"
	if defaultAnswer {
		selector = "[Y/n]"
	}

	for {
		err := Select(&text, fmt.Sprintf("%s %s", message, selector))
		if isEnterErr(err) {
			// empty line or closed/piped stdin:
			// return the default instead of looping forever.
			return defaultAnswer
		}
		if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) {
			return defaultAnswer
		}

		text = strings.TrimSpace(text)
		if text == "" {
			return defaultAnswer
		}

		switch strings.ToLower(text) {
		case "y":
			return true
		case "n":
			return false
		}

		fmt.Println("Invalid input. Please enter 'y' or 'n'.")
	}
}
