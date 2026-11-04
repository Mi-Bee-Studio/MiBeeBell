// Enrich-service presets (ai-roadmap vision-bridge): one-click templates
// for known HTTP taggers. Pure data, no code paths — the settings page
// prefills its service modal from a preset and the operator fills in the
// instance-specific URL/credentials. Presets NEVER carry real hosts,
// addresses or keys (enforced by enrichPresets.test.js).
export const enrichPresets = [
  {
    id: 'nvr-vision',
    // MiBeeNvr AI-detection bridge: any HTTP service accepting the Bell
    // event envelope and returning {"tags":{...},"summary":"..."} can
    // annotate detections (person/vehicle classes, confidence) onto
    // notifications — see docs/integrations/vision.md for the contract.
    name: 'nvr-vision',
    stage: 'pre_dispatch',
    urlHint: 'http://<nvr-host>:<port>/api/bell/enrich',
    headersHint: 'Authorization: Bearer <token>',
    timeoutSeconds: 5,
    docKey: 'presetNvrVisionDoc',
  },
];
