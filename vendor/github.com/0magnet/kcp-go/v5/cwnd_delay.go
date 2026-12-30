// The MIT License (MIT)
//
// Copyright (c) 2015 xtaci
//
// Permission is hereby granted, free of charge, to any person obtaining a copy
// of this software and associated documentation files (the "Software"), to deal
// in the Software without restriction, including without limitation the rights
// to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
// copies of the Software, and to permit persons to whom the Software is
// furnished to do so, subject to the following conditions:
//
// The above copyright notice and this permission notice shall be included in all
// copies or substantial portions of the Software.
//
// THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
// IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
// FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
// AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
// LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
// OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
// SOFTWARE.

package kcp

// KCP_NC_DELAY is the value of nc in NoDelay for congestion control by delay.
// The Reno mode (nc 0) takes every lost packet for congestion and stays near an
// empty window on a path with random loss. No control at all (nc 1) floods a
// narrow path. This mode keeps about delayQueue packets waiting in the path,
// which it reads from how far the RTT is above the lowest one, as FAST TCP does.
// https://doi.org/10.1109/TNET.2006.886335
const KCP_NC_DELAY = 2

const (
	delayInit    = 16 // first window (packets)
	delayMin     = 8  // smallest window (packets)
	delayQueue   = 24 // packets to keep waiting in the path
	delayJitter  = 3  // RTT above the lowest one that is not a queue (ms)
	delayBaseAge = 10_000
)

// delayCwnd is a window for the packets that were sent and not acknowledged.
// It changes once per round, the time in which a window is acknowledged.
type delayCwnd struct {
	wnd      uint32
	inflight uint32 // sent and not acknowledged, neither by sn nor by una
	started  bool   // the first growth, which doubles, is over
	limited  bool   // the window held back a packet in this round

	round      uint32 // the round ends when this sn is acknowledged
	rtt        int32  // lowest RTT of this round, 0 for none
	sent, lost uint32 // segments of this round

	base, basePrev int32 // lowest RTT of this and of the previous age, 0 for none
	baseAt         uint32
	drain          uint32 // window to return to after a round that empties the queue
}

func minRTT(a, b int32) int32 {
	if a == 0 || (b != 0 && b < a) {
		return b
	}
	return a
}

// full reports whether no new segment may be sent.
func (d *delayCwnd) full() bool {
	if d.inflight < max(d.wnd, delayMin) {
		return false
	}
	d.limited = true
	return true
}

func (d *delayCwnd) sample(rtt int32) {
	rtt = max(rtt, 1)
	d.rtt = minRTT(d.rtt, rtt)
	d.base = minRTT(d.base, rtt)
}

// acked is called after an input. una is the oldest segment not acknowledged,
// nxt the next to send, and limit the largest window.
func (d *delayCwnd) acked(now, una, nxt, limit uint32) {
	if d.wnd == 0 {
		d.wnd, d.baseAt, d.round = delayInit, now, nxt
	}
	if d.rtt == 0 || _itimediff(una, d.round) < 0 {
		return
	}
	d.endRound(limit)
	d.round, d.rtt, d.sent, d.lost, d.limited = nxt, 0, 0, 0, false
	if _itimediff(now, d.baseAt) > delayBaseAge {
		// The path may have changed. An emptied queue shows the RTT without our own packets.
		d.basePrev, d.base, d.baseAt = d.base, 0, now
		if d.started {
			d.drain = d.wnd
			d.wnd = max(d.wnd/2, delayMin)
		}
	}
}

func (d *delayCwnd) endRound(limit uint32) {
	if d.drain != 0 {
		d.wnd, d.drain = d.drain, 0
		return
	}
	base := minRTT(d.base, d.basePrev)
	rtt := max(d.rtt-delayJitter, base)
	// Many losses at once are a full buffer that is too short to show in the RTT.
	if d.sent >= delayInit && d.lost*8 > d.sent {
		d.started = true
		d.wnd = max(d.wnd-min(d.wnd/2, uint32(uint64(d.wnd)*uint64(d.lost)/uint64(d.sent))), delayMin)
		return
	}
	held := uint32(uint64(d.wnd) * uint64(base) / uint64(rtt)) // what the path holds without a queue
	if !d.started {
		if d.wnd-held < delayQueue {
			if d.limited {
				d.wnd = min(d.wnd*2, limit)
			}
			return
		}
		d.started = true
	}
	target := held + delayQueue
	if target > d.wnd {
		if !d.limited {
			return
		}
		// A round without any queue may double again, for a path that became faster.
		if held == d.wnd {
			target = max(target, d.wnd+d.wnd/4)
		}
	}
	d.wnd = min(max((d.wnd+target)/2, delayMin), limit)
}

// sendLimit is how many segments may wait for an acknowledgement or for the
// window. A long queue in front of a slow path would only add delay.
func (kcp *KCP) sendLimit() int {
	if kcp.nocwnd != KCP_NC_DELAY {
		return int(kcp.snd_wnd)
	}
	return int(min(max(2*min(kcp.delay.wnd, kcp.rmt_wnd), IKCP_WND_SND), kcp.snd_wnd))
}
