package config

// Clone returns a deep copy of the configuration. Agent.Config() and the
// settings APIs must hand out clones: the previous shallow copy shared map and
// slice backing storage, so a caller could mutate live agent state even when
// UpdateConfig or SaveConfig later failed and rolled back.
func (c Config) Clone() Config {
	out := c
	out.ModelFilters = cloneStringMap(c.ModelFilters)
	out.ModelSearchModes = cloneStringMap(c.ModelSearchModes)
	out.Hotkeys = cloneStringMap(c.Hotkeys)
	if c.MCPServers != nil {
		out.MCPServers = make([]MCPServerConfig, len(c.MCPServers))
		for i, server := range c.MCPServers {
			server.Args = cloneStrings(server.Args)
			server.Env = cloneStringMap(server.Env)
			out.MCPServers[i] = server
		}
	}
	out.ApprovalRules = cloneSlice(c.ApprovalRules)
	out.SafetySettings = cloneSlice(c.SafetySettings)
	out.DisabledTools = cloneStrings(c.DisabledTools)
	out.DisabledToolGroups = cloneStrings(c.DisabledToolGroups)
	if c.Temperature != nil {
		temperature := *c.Temperature
		out.Temperature = &temperature
	}
	return out
}

func cloneStringMap(source map[string]string) map[string]string {
	if source == nil {
		return nil
	}
	out := make(map[string]string, len(source))
	for key, value := range source {
		out[key] = value
	}
	return out
}

func cloneStrings(source []string) []string {
	if source == nil {
		return nil
	}
	return append([]string(nil), source...)
}

func cloneSlice[T any](source []T) []T {
	if source == nil {
		return nil
	}
	return append([]T(nil), source...)
}
