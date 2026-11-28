import { createContext } from "react";

export type WebPanelNavigation = { url: string; request: number };

// Separate from file context so nested previews retain the workspace's Web action.
export const WebPanelNavigationContext = createContext<
  ((url: string) => void) | undefined
>(undefined);
