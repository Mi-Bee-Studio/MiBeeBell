<script>
  import { severityClass, sevLabel } from '../lib/api.js';
  let { sev = 'info', lang = 'zh-CN' } = $props();
</script>

<span class="badge {severityClass(sev)}">{sevLabel(lang, sev)}</span>
