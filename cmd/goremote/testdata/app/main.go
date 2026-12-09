package main

import (
	"encoding/json"
	"os"

	_ "example.test/app/bridge"
	_ "example.test/dependency"
	"goremote/registry"
)

const Large = 1 << 100
const Half = 0.5
const ByteValue uint8 = 7
const AccessValue Access = 3

type Access uint8

var Current User
var goremoteRegistry int

type User struct {
	Name         string
	privateField int
}

type Profile struct {
	*User
}

type Alias = User
type Reader interface{ Read() string }

func (*User) Display() string { return "user" }
func Count() int              { return 42 }
func Identity[T any](v T) T   { return v }
func private()                {}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "serve" {
		serve()
		return
	}
	symbols := registry.Symbols()
	for _, symbol := range symbols {
		if (symbol.Function != nil) != symbol.Bindable {
			panic("wrong native reference for " + symbol.Name)
		}
		switch symbol.Name {
		case "Count":
			if symbol.Function.(func() int)() != 42 {
				panic("registry bound the wrong Count")
			}
		case "Detail":
			if symbol.Function.(func() string)() != "detail" {
				panic("registry bound the wrong Detail")
			}
		}
	}
	if err := json.NewEncoder(os.Stdout).Encode(symbols); err != nil {
		panic(err)
	}
}
