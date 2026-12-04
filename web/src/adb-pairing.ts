export type ADBPairingInvitation = {
  id: string;
  device: string;
  qr: string;
  deadline: number;
};

export function readADBPairingSnapshot(
  snapshot: unknown[],
): ADBPairingInvitation[] {
  // Anchor every duration in this snapshot to the same local receipt time.
  const receivedAt = performance.now();
  return snapshot.flatMap((value) => {
    if (
      !value ||
      typeof value !== "object" ||
      !("id" in value && typeof value.id === "string") ||
      !("device" in value && typeof value.device === "string") ||
      !("qr" in value && typeof value.qr === "string") ||
      !(
        "remaining_ms" in value &&
        typeof value.remaining_ms === "number" &&
        Number.isFinite(value.remaining_ms) &&
        value.remaining_ms > 0
      )
    )
      return [];
    return [
      {
        id: value.id,
        device: value.device,
        qr: value.qr,
        deadline: receivedAt + value.remaining_ms,
      },
    ];
  });
}
