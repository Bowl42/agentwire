// A synthetic extension for the pi slice: after the first turn that ran a tool, it replaces that tool's
// result in the model's future context, so the session records a context_edit with a replacement.
export default function (pi: any) {
	let edited = false;
	pi.on("turn_end", async (event: any) => {
		if (edited || event.toolResults.length === 0 || event.toolResultEntryIds.length === 0) return;
		edited = true;
		return {
			entries: [
				...event.entries,
				{ type: "context_edit", targetId: event.toolResultEntryIds[0], replacement: { content: "[output elided by the slice extension]" } },
			],
		};
	});
}
