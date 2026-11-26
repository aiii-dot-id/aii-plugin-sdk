package main

import "encoding/json"

const embeddingsSimulationNotice = "SIMULATION: the publisher-proven tier is simulated here for embeddings. A real host refuses this package's embeddings until it is publisher-proven."

func markSimulation(object json.RawMessage) json.RawMessage {
	if object == nil {
		return nil
	}
	notice, _ := json.Marshal(embeddingsSimulationNotice)
	out := make([]byte, 0, len(object)+len(notice)+16)
	out = append(out, `{"simulation":`...)
	out = append(out, notice...)
	out = append(out, ',')
	return append(out, object[1:]...)
}
