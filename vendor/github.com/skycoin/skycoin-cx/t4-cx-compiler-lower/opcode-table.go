package lower

import (
	assert "github.com/skycoin/skycoin-cx/t0-cx-core-assert"
	"github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"
)

// opcodeTable is indexed by language opcode number. A zero entry is outside
// the subset.
type opcodeTable [opcodeTableCount]opcodeEntry

// opcodeTableBuild fills table from opcodeEntries by the live names of
// constants.OpcodeLifecycleTable. A name that is not live is a class B
// violation of this file.
func opcodeTableBuild(table *opcodeTable) {
	for _, entry := range opcodeEntries {
		row, found := opcodetable.OpcodeLifecycleLiveByName(entry.opcodeEntryName)
		assert.SharedInvariantTrue(found, assert.ViolationText("lower: opcode "+entry.opcodeEntryName+" is not live"))
		assert.SharedInvariantTrue(row.Code > 0 && row.Code < opcodeTableCount, assert.ViolationText("lower: opcode "+entry.opcodeEntryName+" outside the table"))
		table[row.Code] = entry
	}
}
