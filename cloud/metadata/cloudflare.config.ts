import { bindings, defineConfig, triggers } from "cf/config";

export default defineConfig({
	worker: {
		name: "bask-metadata",
		compatibilityDate: "2026-09-08",
		entrypoint: "src/index.js",
		observability: {
			enabled: true,
		},
		domains: [
			"metadata.baskmedia.app",
		],
		triggers: [
			// Off the hour, when everybody else's run.
			triggers.scheduled({ schedule: "23 * * * *" }),
		],
		env: {
			// TMDB_KEY is a secret and is set apart from any deploy.
			COMMIT: bindings.text(process.env.COMMIT ?? ""),
			// The ids of the servers it is for, with commas, or empty for every
			// linked one. TMDB's word is needed before it is empty.
			SERVERS: bindings.text("rhOA2QPsxDPYan3fuEYhVA"),
			DB: bindings.d1({
				name: "bask-metadata",
				id: "c9ac8d2b-bf3c-4233-890d-3d6180a28f33",
			}),
			ACCOUNTS: bindings.worker({ worker: "bask-cloud" }),
			// A first pass over a large library asks thousands of questions, and
			// this is far above what one server gets through in a minute.
			RATE_LIMIT: bindings.rateLimit({
				namespace: "2",
				simple: {
					limit: 1500,
					period: 60,
				},
			}),
		},
	},
});
