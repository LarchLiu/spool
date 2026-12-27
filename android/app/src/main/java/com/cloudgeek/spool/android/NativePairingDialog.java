package com.cloudgeek.spool.android;

import android.widget.TextView;

final class NativePairingDialog extends NativeDialog {
    NativePairingDialog(NativeUi parent, RelayPairing pairing, Runnable confirmed) {
        super(parent, parent.t("Confirm server identity"), parent.t("Close"));
        NativeUi ui = this.ui;
        body.addView(NativeDomainPresentation.label(ui, ui.t("Compare this identity with Spool Desktop before connecting."), "text.ui", 13, ui.text));
        body.addView(NativeDomainPresentation.gap(ui, 16));
        body.addView(NativeDomainPresentation.heading(ui, ui.t("Relay HTTPS address"), "text.heading.sm", 12));
        TextView address = NativeDomainPresentation.label(ui, pairing.relay, "text.ui", 13, ui.text); address.setTextIsSelectable(true); body.addView(address);
        body.addView(NativeDomainPresentation.gap(ui, 16));
        body.addView(NativeDomainPresentation.heading(ui, ui.t("Server identity (SHA-256)"), "text.heading.sm", 12));
        TextView identity = NativeDomainPresentation.label(ui, pairing.fingerprint, "text.ui", 13, ui.text); identity.setTextIsSelectable(true);
        presentation.textTypeface(identity, "monospace"); body.addView(identity);
        body.addView(NativeDomainPresentation.gap(ui, 16));
        body.addView(NativeDomainPresentation.label(ui, ui.t("After pairing, sign in with your Spool account."), "text.secondary", 12, ui.muted));
        body.addView(NativeDomainPresentation.gap(ui, 16));
        actions.addView(presentation.quiet(ui.t("Cancel"), this::dismiss));
        actions.addView(NativeDomainPresentation.button(ui, ui.t("Confirm and connect"), true, () -> { dismiss(); confirmed.run(); }));
    }
}
