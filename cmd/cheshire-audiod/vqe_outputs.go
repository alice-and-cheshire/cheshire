// vqe_outputs.go: the VQE outputs of one tick.
package main

import "github.com/alice-and-cheshire/cheshire/internal/audio/yevil"

// vqeOutputs: each VQE channel is read from the library EXACTLY ONCE per
// period: a repeated GetOutputChannelData returns nothing (found live on
// 2026-10-25: the spotter heard speech while VAD on "the same" channel heard silence). The
// AEC channel used to be read by the probe and then again by the spotter feed with
// CHESHIRE_SPOTTER_FEED containing aec0, and the spotter went deaf silently (B4). Now every reader
// of the tick takes channels from here.
type vqeOutputs struct {
	vqe  vqeFace
	keys []feedChan
	data [][]float32
	errs []error
}

// reset starts a new period: the cache is empty.
func (o *vqeOutputs) reset(vqe vqeFace) {
	o.vqe = vqe
	o.keys, o.data, o.errs = o.keys[:0], o.data[:0], o.errs[:0]
}

// get returns a channel of this period: the first call reads VQE, the rest read the cache (together with the error).
func (o *vqeOutputs) get(t yevil.OutputChannelType, idx int) ([]float32, error) {
	k := feedChan{t, idx}
	for i, have := range o.keys {
		if have == k {
			return o.data[i], o.errs[i]
		}
	}
	d, err := o.vqe.Out(t, idx)
	o.keys = append(o.keys, k)
	o.data = append(o.data, d)
	o.errs = append(o.errs, err)
	return d, err
}
