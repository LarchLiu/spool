// Compatibility entry point: the mapping and colors have one validated JSON source.
import { readPaletteModel } from '../../tools/generate-design-tokens.mjs';

export const webPaletteBindings = readPaletteModel().bindings;
