<script>
  import { severityClass } from '../lib/api.js';
  let { sev = 'info' } = $props();
  const label = { info: 'INFO', warning: 'WARN', error: 'ERROR', critical: 'CRIT' };
</script>

<span class="badge {severityClass(sev)}">{label[sev] ?? sev.toUpperCase()}</span>
