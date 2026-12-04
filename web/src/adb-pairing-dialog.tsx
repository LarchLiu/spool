import { useEffect, useLayoutEffect, useRef, useState } from "react";
import { X } from "lucide-react";
import type { Translator } from "./i18n";
import type { ADBPairingInvitation } from "./adb-pairing";
import "./adb-pairing-dialog.css";

// Both Desktop and Web receive only the current server/account's invitations.
// Dismissal is local: another signed-in screen can still be used for scanning.
export function ADBPairingInvitations({
  invitations,
  t,
}: {
  invitations: ADBPairingInvitation[];
  t: Translator;
}) {
  const [dismissed, setDismissed] = useState<Set<string>>(() => new Set());
  const [selectedID, setSelectedID] = useState<string>();
  const [, refreshCountdown] = useState(0);
  const now = performance.now();
  const active = invitations.filter(
    ({ id, deadline }) => deadline > now && !dismissed.has(id),
  );
  const invitation = active.find(({ id }) => id === selectedID) ?? active[0];
  const open = !!invitation;
  useEffect(() => {
    if (!open) return;
    const timer = setInterval(() => refreshCountdown((tick) => tick + 1), 250);
    return () => clearInterval(timer);
  }, [open]);
  // Keep showing the same device when another invitation arrives or the
  // server reorders the snapshot. Switch only when that invitation is gone.
  useEffect(() => setSelectedID(invitation?.id), [invitation?.id]);
  return invitation ? (
    <ADBPairingDialog
      invitation={invitation}
      options={active}
      onSelect={setSelectedID}
      seconds={Math.ceil((invitation.deadline - now) / 1000)}
      t={t}
      onClose={() =>
        setDismissed(
          (old) => new Set([...old, ...active.map(({ id }) => id)].slice(-128)),
        )
      }
    />
  ) : null;
}

function ADBPairingDialog({
  invitation,
  options,
  onSelect,
  seconds,
  t,
  onClose,
}: {
  invitation: ADBPairingInvitation;
  options: ADBPairingInvitation[];
  onSelect: (id: string) => void;
  seconds: number;
  t: Translator;
  onClose: () => void;
}) {
  const dialog = useRef<HTMLDialogElement>(null);
  useLayoutEffect(() => {
    const node = dialog.current;
    if (!node) return;
    const doc = node.ownerDocument;
    const previous = doc.activeElement;
    node.showModal();
    return () => {
      // Close while still connected so that the document isn't left inert
      // when restoring focus. Don't steal focus from a newer modal.
      const restore =
        node.contains(doc.activeElement) || doc.activeElement === doc.body;
      node.close();
      if (
        restore &&
        previous instanceof HTMLElement &&
        previous.isConnected &&
        doc.activeElement !== previous
      )
        previous.focus({ preventScroll: true });
    };
  }, []);
  const nameCounts = new Map<string, number>();
  const labels = options.map(({ device }) => {
    const count = (nameCounts.get(device) ?? 0) + 1;
    nameCounts.set(device, count);
    return { device, count };
  });
  return (
    <dialog
      ref={dialog}
      className="appearance-dialog adb-pairing-dialog"
      aria-labelledby="adb-pairing-title"
      onCancel={(event) => {
        event.preventDefault();
        onClose();
      }}
    >
      <div className="dialog-heading">
        <h2 id="adb-pairing-title">{t("Pair this phone with the server")}</h2>
        <button
          type="button"
          className="icon"
          aria-label={t("Close")}
          onClick={onClose}
        >
          <X size={19} />
        </button>
      </div>
      {options.length > 1 ? (
        <label className="adb-pairing-device-picker">
          {t("Choose a device to pair")}
          <select
            value={invitation.id}
            onChange={(event) => onSelect(event.currentTarget.value)}
          >
            {options.map(({ id }, index) => {
              const { device, count } = labels[index];
              return (
                <option key={id} value={id}>
                  {(nameCounts.get(device) ?? 0) > 1
                    ? `${device} · ${count}`
                    : device}
                </option>
              );
            })}
          </select>
        </label>
      ) : (
        <p className="adb-pairing-device">{invitation.device}</p>
      )}
      <p>
        {t(
          "On the phone, open Developer options → Wireless debugging → Pair device with QR code, then scan this code.",
        )}
      </p>
      <img
        className="adb-pairing-qr"
        src={invitation.qr}
        alt={t("ADB pairing QR code")}
        width={288}
        height={288}
      />
      <p className="adb-pairing-countdown" role="timer">
        {t("QR code expires in {seconds}s", { seconds })}
      </p>
    </dialog>
  );
}
