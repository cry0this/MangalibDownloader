package console

import (
	"fmt"
	"slices"
	"strings"
)

func Select[T any](data *T, message string) error {
	fmt.Printf("%s: ", message)
	_, err := fmt.Scanln(data)
	return err
}

func SelectWithDefaultValue[T any](data *T, message string, defaultValue T) error {
	msg := fmt.Sprintf("%s [%v]", message, defaultValue)

	if err := Select(data, msg); err != nil {
		if err.Error() == "unexpected newline" {
			*data = defaultValue
			return nil
		}
		return err
	}

	return nil
}

func Confirm(message string, defaultAnswer bool) bool {
	var input string

	var selector string
	if defaultAnswer {
		selector = "[Y/n]"
	} else {
		selector = "[y/N]"
	}

	for {
		Select(&input, fmt.Sprintf("%s %s", message, selector))
		if slices.Contains([]string{"y", "n", ""}, input) {
			break
		}
		fmt.Println("Invalid input. Please enter 'y' or 'n'.")
	}
	return strings.ToLower(input) == "y" || (input == "" && defaultAnswer)
}
