package jsonfmt_test

import (
	"fmt"
	"log"
	"os"

	"github.com/paulourio/go-jsonfmt"
)

func ExampleFormat() {
	src := []byte(`{"people":[{"id":1,"name":"Bob","email":"bob@example.com"},{"id":22,"name":"Carol"}],"scores":[1.5,22.25,3]}`)
	opt := jsonfmt.DefaultOptions()
	opt.Width = 72
	out, err := jsonfmt.Format(src, opt)
	if err != nil {
		log.Fatal(err)
	}
	os.Stdout.Write(out)
	// Output:
	// {
	//     "people": [
	//         {"id":  1, "name": "Bob",   "email": "bob@example.com"},
	//         {"id": 22, "name": "Carol"                            }
	//     ],
	//     "scores": [1.5, 22.25, 3]
	// }
}

// A Formatter keeps its buffers between documents; appending into one
// output buffer allocates nothing once the buffers have grown.
func ExampleFormatter_Append() {
	f, err := jsonfmt.NewFormatter(jsonfmt.DefaultOptions())
	if err != nil {
		log.Fatal(err)
	}
	var out []byte
	for _, doc := range []string{`[1,2,3]`, `{"a":true,"bb":null}`} {
		if out, err = f.Append(out, []byte(doc)); err != nil {
			log.Fatal(err)
		}
	}
	os.Stdout.Write(out)
	// Output:
	// [1, 2, 3]
	// {"a": true, "bb": null}
}

func ExampleSyntaxError() {
	_, err := jsonfmt.Format([]byte("{\n  \"a\": 1,\n}"), jsonfmt.DefaultOptions())
	fmt.Println(err)
	// Output:
	// 3:1: expected string object key, found '}'
}
