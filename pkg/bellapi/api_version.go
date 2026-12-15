package bellapi

// APIVersion is the plugin contract version (plugin-dev spec): the shape of
// bellapi.Channel / RenderedMessage / QuotaLimiter a plugin is written
// against. A plugin declares the version it targets; the registrar refuses
// mismatches instead of misbehaving at send time. Bump on any breaking
// change to those types.
const APIVersion = 1
