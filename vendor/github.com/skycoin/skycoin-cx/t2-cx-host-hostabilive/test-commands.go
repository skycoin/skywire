package hostabilive

import (
	hostabi "github.com/skycoin/skycoin-cx/t1-cx-core-hostabi"
)

func testSumProduct(command hostabi.Command) {
	a, b := command.CommandField(hostabi.TestSumProductFirstNumberOffset), command.CommandField(hostabi.TestSumProductSecondNumberOffset)
	command.CommandFieldSet(hostabi.TestSumProductSumOffset, a+b)
	command.CommandFieldSet(hostabi.TestSumProductProductOffset, a*b)
}
