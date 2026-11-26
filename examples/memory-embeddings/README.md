# memory-embeddings

A memory through the identity's own embeddings provider:
`memory.remember` embeds each text with `sdk.Embeddings.Create`,
`memory.recall` ranks by cosine similarity, and `memory.forget` removes
one. It requests `ring4.kv` and `model.embeddings`; the operator grants
`kv` and `embeddings` and names an embeddings model on the provider.

    aiisdk build
    aiisdk test -grant kv -grant embeddings
    aiisdk test -grant kv -grant embeddings -simulate-publisher-embeddings -cases tests-simulated

The default run checks the host’s refusal for an unsigned package. Host embeddings require a publisher-proven tier. The explicit simulation tests the plugin’s store and recall logic with local hashed-word vectors and temporary KV. Each simulated result carries a notice identifying its scope.

Each memory is stored with the model that embedded it, and a recall
compares only the memories of the model that embedded the query: a
vector means something only beside vectors of the same model, and two
models may share a width. When the operator names another embeddings
model, the memories of the old one are passed over and counted
(`skipped_other_model`), not ranked on a number about nothing; they are
found again under their own model, or once remembered anew. A case can
have the stand-in answer as another model with `"embeddings_model"`.
