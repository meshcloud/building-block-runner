const buckets = [0.01, 0.05, 0.1, 0.5, 1, 5, 30, 300];
const requests = 'building_block_runner_cache_requests_total';
const duration = 'building_block_runner_cache_serve_duration_seconds';

function result(r) {
    if (Number(r.variables.status) >= 500) {
        return 'error';
    }
    switch (r.variables.upstream_cache_status) {
        case 'HIT':
        case 'UPDATING':
        case 'REVALIDATED':
            return 'hit';
        case 'STALE':
            return 'stale';
        default:
            return 'miss';
    }
}

function count(r) {
    const kind = r.variables.kind;
    if (kind) {
        const dict = ngx.shared.metrics;
        const labels = `kind="${kind}",result="${result(r)}"`;
        const seconds = Number(r.variables.request_time);
        dict.incr(`${requests}{${labels}}`, 1, 0);
        dict.incr(`${duration}_count{${labels}}`, 1, 0);
        dict.incr(`${duration}_sum{${labels}}`, seconds, 0);
        buckets.forEach((le) => {
            if (seconds <= le) {
                dict.incr(`${duration}_bucket{${labels},le="${le}"}`, 1, 0);
            }
        });
    }
    return '';
}

function render(r) {
    const values = {};
    ngx.shared.metrics.items().forEach((item) => {
        values[item[0]] = item[1];
    });
    const labelSets = Object.keys(values)
        .filter((key) => key.startsWith(`${requests}{`))
        .map((key) => key.slice(requests.length + 1, -1))
        .sort();
    const lines = [`# HELP ${requests} Requests to the cache.`, `# TYPE ${requests} counter`];
    labelSets.forEach((labels) => lines.push(`${requests}{${labels}} ${values[`${requests}{${labels}}`]}`));
    lines.push(`# HELP ${duration} Time until the cache wrote the response, including the transfer to the client.`);
    lines.push(`# TYPE ${duration} histogram`);
    labelSets.forEach((labels) => {
        const count = values[`${duration}_count{${labels}}`] || 0;
        buckets.forEach((le) => {
            lines.push(`${duration}_bucket{${labels},le="${le}"} ${values[`${duration}_bucket{${labels},le="${le}"}`] || 0}`);
        });
        lines.push(`${duration}_bucket{${labels},le="+Inf"} ${count}`);
        lines.push(`${duration}_sum{${labels}} ${values[`${duration}_sum{${labels}}`] || 0}`);
        lines.push(`${duration}_count{${labels}} ${count}`);
    });
    r.headersOut['Content-Type'] = 'text/plain; version=0.0.4';
    r.return(200, `${lines.join('\n')}\n`);
}

export default { count, render };
