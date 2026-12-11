import { createLucideIcon, type LucideProps } from "lucide-react";

const VoiceMessage = createLucideIcon("VoiceMessage", [
  ["path", { d: "M3 7a2 2 0 0 1 2 -2h14a2 2 0 0 1 2 2v8a2 2 0 0 1 -2 2H5a2 2 0 0 1 -2 -2Z", key: "bubble" }],
  ["path", { d: "M7 17v3l3 -3", key: "tail" }],
  ["path", { d: "m6 11 2 -2 2 2 2 -2 2 2 2 -2 2 2", key: "waveform" }],
]);

export function VoiceMessageIcon(props: LucideProps) {
  return <VoiceMessage strokeWidth={1.5} {...props} />;
}
