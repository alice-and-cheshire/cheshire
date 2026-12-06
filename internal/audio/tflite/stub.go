//go:build !(cgo && linux && arm)

// Stub for platforms without cgo/linux/arm: the API is kept so that the rest of the
// project builds and is tested on the dev machine without the stock library.

package tflite

type (
	// Library: libtflite.so is not loaded here.
	Library struct{}
	// Model is a model (never created on this platform); the tensor descriptions
	// are needed by the shared Inputs and Outputs.
	Model struct {
		inputs, outputs []TensorInfo
	}
)

func Open(path string) (*Library, error) { return nil, ErrUnavailable }

func (l *Library) Close() error { return nil }

func (l *Library) ReadModel(path string) (*Model, error) { return nil, ErrUnavailable }
func (l *Library) NewModel(path string) (*Model, error)  { return nil, ErrUnavailable }
func (l *Library) NewModelWithResolver(path, tag string, xnnpack, nnapi bool) (*Model, error) {
	return nil, ErrUnavailable
}
func (l *Library) NewModelWithResolverThreads(path, tag string, xnnpack, nnapi bool, threads int) (*Model, error) {
	return nil, ErrUnavailable
}

func (m *Model) Close() error { return nil }

func (m *Model) SetInput(index int, data []byte) error { return ErrUnavailable }
func (m *Model) Invoke() error                         { return ErrUnavailable }
func (m *Model) Output(index int) ([]byte, error)      { return nil, ErrUnavailable }
func (m *Model) ResizeInput(index int, shape []int) error {
	return ErrUnavailable
}
