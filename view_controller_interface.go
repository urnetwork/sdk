//go:build !ios_extension

package sdk

type ViewController interface {
	Close()
	Start()
	Stop()
}
