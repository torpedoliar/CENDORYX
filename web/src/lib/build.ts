/** The agent simulator and style tile exist in `pnpm dev` and the one-file sample build, not in a release. */
export const INTERNAL_SCREENS = import.meta.env.DEV || import.meta.env.MODE === 'singlefile'
