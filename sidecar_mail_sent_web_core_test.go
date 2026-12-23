//go:build !ios_extension && !js && !ios && !android

package sdk

// sidecar_mail_sent_web_core_test.go -- the pictures of a message that are on the
// web, asked for through the ur daemon.

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/urnetwork/sidecar"
)

// Pictures from the web through the daemon: begun by one call, read by their
// numbers in it, and none where the daemon loads none.
func TestMailWebPicturesThroughTheDaemon(t *testing.T) {
	load, said, answer := sidecar.NewId(), "", ""
	var refusal error
	backend := &sidecarMailRemoteBackend{remote: &testMailDraftDaemon{answer: func(method string, params any, reply any) error {
		encoded, _ := json.Marshal(params)
		said = method + " " + string(encoded)
		if refusal != nil {
			return refusal
		}
		return json.Unmarshal([]byte(answer), reply)
	}}}
	ref := sidecar.MailMessageRef{Month: 202612, Id: sidecar.NewId()}
	answer = `{"load":"` + load.String() + `"}`
	if got, err := backend.loadSentPictures(t.Context(), ref); err != nil || got != load || said != `mail.load_pictures {"network":"a-network","id":"`+ref.String()+`"}` {
		t.Fatalf("it began %s by %s: %v", got, said, err)
	}
	answer = `{"type":"image/png","width":2,"height":1,"trust":"untrusted","data":"AQID"}`
	image, err := backend.readLoadedPicture(t.Context(), ref, load, 4)
	if err != nil || image.Width != 2 || len(image.Data) != 3 || said != `mail.read_picture {"network":"a-network","id":"`+ref.String()+`","picture":4,"load":"`+load.String()+`"}` {
		t.Fatalf("it read %+v by %s: %v", image, said, err)
	}
	answer = `{"refused":true}`
	if _, err := backend.readLoadedPicture(t.Context(), ref, load, 4); !errors.Is(err, sidecar.ErrMailSentPicture) {
		t.Errorf("a picture it does not show: %v", err)
	}
	if _, err := backend.readSentPicture(t.Context(), ref, 1); said != `mail.read_picture {"network":"a-network","id":"`+ref.String()+`","picture":1}` {
		t.Errorf("one inside the message by %s: %v", said, err)
	}
	answer = `{"off":true}`
	if _, err := backend.loadSentPictures(t.Context(), ref); !errors.Is(err, sidecar.ErrMailSentPicturesOff) {
		t.Errorf("a daemon with no way out: %v", err)
	}
	refusal = &sidecarControlError{Code: sidecarControlCodeMethodNotFound, Message: "no such method"}
	if _, err := backend.loadSentPictures(t.Context(), ref); !errors.Is(err, sidecar.ErrMailSentPicturesOff) {
		t.Errorf("an older daemon: %v", err)
	}
}
