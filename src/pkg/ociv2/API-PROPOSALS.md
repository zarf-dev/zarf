# OCI SDK API proposals

Prioritize verified streaming and index publication because both affect how callers handle errors. Constructor and copy API changes can follow.

## Verified blob streaming

`FetchLayerReader` returns an ORAS `VerifyReader`. The caller must explicitly verify the contents after reading, and the reader provides no way to close the underlying response.

Replace it with `CopyBlob(ctx context.Context, desc ocispec.Descriptor, dst io.Writer) error`. The method should close the source and verify the size and digest before returning success. Keep `Fetch` for callers that need to manage the response stream themselves.

## Index staging and tagging

`UpdateIndex` changes the remote's configured reference before the write succeeds. `UpdateIndexWithDescriptor` stages an index by digest so component publishing can sign it before updating the tag.

Share the index-building logic and expose two operations. `StageIndex` writes the index by digest and returns its descriptor. `Tag` assigns a tag to that descriptor. Both can leave the remote's configured reference unchanged. Component publishing can stage, sign, and tag in that order.

## Typed references and platform selection

Callers that already hold an `ociv2.Reference` currently format it as a string for `NewOrasRemote` to parse again. Use `NewRemote(ref Reference, opts ...Modifier)` and parse raw strings at the input boundary.

Make platform selection explicit for each operation. `Resolve` would return the descriptor addressed by the reference, including an index when the reference points to one. `ResolveManifest` would take an OCI platform and select its manifest. This lets a single remote inspect an index and resolve several architectures.

## Layer copy options

Typical pull callers call `GetDefaultCopyOpts`, set concurrency, and pass the ORAS options back to `CopyToTarget`. Expose `CopyLayers` with Zarf-owned options for concurrency and progress. Keep `Repo()` and custom storage available for callers that need direct ORAS access.
