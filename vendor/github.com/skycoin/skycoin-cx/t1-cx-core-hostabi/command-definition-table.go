// Package hostabi is the base of the CX host ABI, docs/CxHostAbi.md. A command
// is one struct in the ring of a program, and a CommandHost answers it in place.
package hostabi

//go:generate go run ../t2-cx-tools-hostabigen -root ..

// CommandDefinitionTable is every command in number order. The numbers left out
// are planned for directories, network, sound and graphics. Run make
// generate-hostabi after a change. Read only.
var CommandDefinitionTable = [...]CommandDefinition{
	{0x0001, "test_sum-product", []CommandFieldName{"first_number", "second_number"}, []CommandFieldName{"sum", "product"}, CommandBytesNone},
	{0x8002, "string_create", []CommandFieldName{"byte_count"}, []CommandFieldName{"string_gid"}, CommandBytesInput},
	{0x0003, "string_reference-remove", []CommandFieldName{"string_gid"}, nil, CommandBytesNone},
	{0x0004, "buffer_create", []CommandFieldName{"byte_count"}, []CommandFieldName{"buffer_gid", "buffer_address"}, CommandBytesNone},
	{0x0005, "buffer_reference-add", []CommandFieldName{"buffer_gid"}, nil, CommandBytesNone},
	{0x0006, "buffer_reference-remove", []CommandFieldName{"buffer_gid"}, nil, CommandBytesNone},
	{0x8007, "buffer_bytes-write", []CommandFieldName{"buffer_gid", "buffer_position", "byte_count"}, nil, CommandBytesInput},
	{0x8008, "buffer_bytes-read", []CommandFieldName{"buffer_gid", "buffer_position", "byte_count"}, nil, CommandBytesOutput},
	{0x0009, "file_open-read", []CommandFieldName{"path_string_gid"}, []CommandFieldName{"file_gid"}, CommandBytesNone},
	{0x000A, "file_open-write", []CommandFieldName{"path_string_gid"}, []CommandFieldName{"file_gid"}, CommandBytesNone},
	{0x000B, "file_open-append", []CommandFieldName{"path_string_gid"}, []CommandFieldName{"file_gid"}, CommandBytesNone},
	{0x000C, "file_create", []CommandFieldName{"path_string_gid"}, []CommandFieldName{"file_gid"}, CommandBytesNone},
	{0x000D, "file_close", []CommandFieldName{"file_gid"}, nil, CommandBytesNone},
	{0x000E, "file_bytes-read", []CommandFieldName{"file_gid", "file_position", "buffer_gid", "buffer_position", "byte_count"}, []CommandFieldName{"byte_count_read"}, CommandBytesNone},
	{0x000F, "file_bytes-write", []CommandFieldName{"file_gid", "file_position", "buffer_gid", "buffer_position", "byte_count"}, []CommandFieldName{"byte_count_written"}, CommandBytesNone},
	{0x0010, "file_size-read", []CommandFieldName{"file_gid"}, []CommandFieldName{"file_byte_count"}, CommandBytesNone},
	{0x0011, "file_remove", []CommandFieldName{"path_string_gid"}, nil, CommandBytesNone},
	{0x001A, "clock-monotonic_nanoseconds-read", nil, []CommandFieldName{"nanoseconds"}, CommandBytesNone},
	{0x001B, "random_i64-generate", nil, []CommandFieldName{"number"}, CommandBytesNone},
	{0x0029, "clock-wall_nanoseconds-read", nil, []CommandFieldName{"nanoseconds"}, CommandBytesNone},
	{0x002A, "clock-monotonic_nanoseconds-wait", []CommandFieldName{"wait_nanoseconds"}, nil, CommandBytesNone},
}

// CommandDefinitionOf returns the row of commandType, nil for an unknown one.
func CommandDefinitionOf(commandType CommandType) *CommandDefinition {
	for index := range CommandDefinitionTable {
		if CommandDefinitionTable[index].CommandDefinitionType == commandType {
			return &CommandDefinitionTable[index]
		}
	}
	return nil
}
