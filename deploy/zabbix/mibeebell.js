// MiBeeBell webhook media script for Zabbix 6.0+ (issue #5).
//
// This is the Zabbix-side integration: Zabbix webhook media types PACK the
// payload on the sender side (the standard way Zabbix integrates with any
// receiver), so Bell only needs its generic webhook ingest.
//
// Media type setup (Administration → Media types → Webhook, or import
// mibeebell_mediatype.yaml):
//   Script parameters:
//     1 {ALERT.SENDTO}      → Bell URL, e.g. http://192.0.2.10:9080/api/ingest/webhook/<token>
//     2 {EVENT.ID}          → used as source_ref / dedup pairing
//     3 {TRIGGER.ID}        → stable identity for the dedup key
//     4 {TRIGGER.SEVERITY}  → 0..5
//     5 {EVENT.NAME}        → title
//     6 {EVENT.VALUE}       → 1 = problem, 0 = resolved
//     7 {EVENT.DATE} {EVENT.TIME} → human-readable moment
//     8 {HOST.NAME}         → origin host
//
// Bell severity mapping (Zabbix 0..5 → info|warning|error|critical):
//   0 Not classified / 1 Information → info
//   2 Warning / 3 Average           → warning
//   4 High                          → error
//   5 Disaster                      → critical

var SEVERITY = {
  0: 'info', 1: 'info',
  2: 'warning', 3: 'warning',
  4: 'error',
  5: 'critical'
};

try {
  var params = JSON.parse(value);

  var severity = SEVERITY[parseInt(params.zbxEventSeverity, 10)] || 'warning';
  var resolved = params.zbxEventValue === '0' || params.zbxEventValue === 0;

  var payload = {
    type: 'zabbix.trigger',
    severity: severity,
    title: params.zbxEventName || 'Zabbix event ' + params.zbxEventId,
    body: 'host: ' + (params.zbxHostName || 'unknown') + '\n' +
          'event: ' + params.zbxEventId + '\n' +
          'date: ' + (params.zbxEventDate || '') + ' ' + (params.zbxEventTime || ''),
    source_ref: 'zabbix/' + params.zbxTriggerId,
    tags: { host: params.zbxHostName || '' },
    resolved: resolved,
    dedup_key: 'zabbix/' + params.zbxTriggerId
  };

  var req = new CurlHttpRequest();
  req.AddHeader('Content-Type: application/json');
  var resp = req.Post(params.bellUrl, JSON.stringify(payload));

  if (req.Status() < 200 || req.Status() >= 300) {
    throw 'Bell responded ' + req.Status() + ': ' + resp;
  }
  return 'OK';
} catch (err) {
  throw 'MiBeeBell media failed: ' + err;
}
