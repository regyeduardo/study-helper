import base from './playwright.dois-aparelhos.config'

/** Spec 008 (T054, SC-001): with the structure on, the browser talks only to the app and the API (backend and app of its own). */
export default { ...base, testMatch: 'isolamento-rede.spec.ts', outputDir: `${base.outputDir}-isolamento` }
