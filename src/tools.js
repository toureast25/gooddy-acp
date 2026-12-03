const { DEFAULT_PROMPTS } = require('./prompts');

function parseToolCalls(text) {
    const calls = [];
    const sources = [];
    const pattern = /```gooddy-tools\s*\r?\n([\s\S]*?)```/gi;
    let match;
    while ((match = pattern.exec(String(text || '')))) sources.push(match[1]);
    if (!sources.length) {
        const rendered = /(?:^|\r?\n)[ \t]*gooddy-tools[ \t]*\r?\n([\s\S]*?)(?=\r?\n[ \t]*(?:Используйте код с осторожностью|Use code with caution)\.?[ \t]*(?:\r?\n|$)|$)/i.exec(String(text || ''));
        if (rendered) sources.push(rendered[1]);
    }
    for (const source of sources) {
        let payload;
        try {
            payload = JSON.parse(source);
        } catch {
            throw new Error('Google AI Mode returned an invalid gooddy-tools JSON block');
        }
        for (const item of Array.isArray(payload) ? payload : [payload]) {
            if (!item || typeof item !== 'object') continue;
            const id = item.tool || item.name;
            if (typeof id !== 'string' || !id.trim()) throw new Error('A gooddy-tools call has no tool name');
            if (item.arguments !== undefined && (!item.arguments || typeof item.arguments !== 'object' || Array.isArray(item.arguments))) {
                throw new Error('Tool arguments must be a JSON object: ' + id);
            }
            calls.push({ id: id.trim(), arguments: item.arguments || {} });
        }
    }
    return calls;
}

function validateToolArguments(tool, args) {
    const root = tool?.inputSchema || { type: 'object' };

    function dereference(schema, seen = new Set()) {
        if (!schema || typeof schema !== 'object' || typeof schema.$ref !== 'string' || !schema.$ref.startsWith('#/')) return schema || {};
        if (seen.has(schema.$ref)) return {};
        seen.add(schema.$ref);
        let target = root;
        for (const part of schema.$ref.slice(2).split('/')) {
            const key = part.replace(/~1/g, '/').replace(/~0/g, '~');
            target = target?.[key];
        }
        return dereference(target, seen);
    }

    function check(value, sourceSchema, path) {
        const schema = dereference(sourceSchema);
        if (schema.anyOf && !schema.anyOf.some((item) => !check(value, item, path))) return path + ' does not match any allowed schema';
        if (schema.oneOf && schema.oneOf.filter((item) => !check(value, item, path)).length !== 1) return path + ' must match exactly one allowed schema';
        if (schema.allOf) {
            for (const item of schema.allOf) {
                const error = check(value, item, path);
                if (error) return error;
            }
        }
        if (schema.enum && !schema.enum.some((item) => JSON.stringify(item) === JSON.stringify(value))) return path + ' must be one of the enum values';
        if (schema.const !== undefined && JSON.stringify(schema.const) !== JSON.stringify(value)) return path + ' does not match const';

        const types = schema.type ? (Array.isArray(schema.type) ? schema.type : [schema.type]) : [];
        const matches = {
            object: value !== null && typeof value === 'object' && !Array.isArray(value),
            array: Array.isArray(value),
            string: typeof value === 'string',
            number: typeof value === 'number' && Number.isFinite(value),
            integer: Number.isInteger(value),
            boolean: typeof value === 'boolean',
            null: value === null,
        };
        if (types.length && !types.some((type) => matches[type])) return path + ' must be ' + types.join(' or ');
        if (matches.object) {
            for (const key of schema.required || []) {
                if (!Object.hasOwn(value, key)) return path + '.' + key + ' is required';
            }
            const properties = schema.properties || {};
            for (const [key, item] of Object.entries(value)) {
                if (properties[key]) {
                    const error = check(item, properties[key], path + '.' + key);
                    if (error) return error;
                } else if (schema.additionalProperties === false) {
                    return path + '.' + key + ' is not allowed';
                } else if (schema.additionalProperties && typeof schema.additionalProperties === 'object') {
                    const error = check(item, schema.additionalProperties, path + '.' + key);
                    if (error) return error;
                }
            }
        }
        if (matches.array) {
            if (schema.minItems !== undefined && value.length < schema.minItems) return path + ' needs at least ' + schema.minItems + ' item(s)';
            if (schema.maxItems !== undefined && value.length > schema.maxItems) return path + ' allows at most ' + schema.maxItems + ' item(s)';
            if (schema.items) {
                for (let index = 0; index < value.length; index++) {
                    const error = check(value[index], schema.items, path + '[' + index + ']');
                    if (error) return error;
                }
            }
        }
        if (matches.string) {
            if (schema.minLength !== undefined && value.length < schema.minLength) return path + ' is too short';
            if (schema.maxLength !== undefined && value.length > schema.maxLength) return path + ' is too long';
            if (schema.pattern) {
                try {
                    if (!new RegExp(schema.pattern).test(value)) return path + ' does not match the required pattern';
                } catch {}
            }
        }
        if (matches.number || matches.integer) {
            if (schema.minimum !== undefined && value < schema.minimum) return path + ' is below the minimum';
            if (schema.maximum !== undefined && value > schema.maximum) return path + ' is above the maximum';
        }
        return '';
    }

    return check(args, root, 'arguments');
}

function buildToolManifest(tools, prompts = DEFAULT_PROMPTS) {
    const manifest = prompts?.toolManifest || DEFAULT_PROMPTS.toolManifest;
    // The raw Coddy scheduler is opt-in. When it is not advertised, say so
    // explicitly so the model does not invent scheduled work or wait for a
    // later turn; every task must finish in the current dialogue.
    const hasScheduler = tools.some((entry) => /\/scheduler\/jobs/.test(String(entry.id || '')));
    const ids = new Set(tools.map((entry) => String(entry.id || '')));
    const guidance = Object.entries(manifest.guidance || {})
        .filter(([id]) => ids.has(id))
        .map(([, text]) => text);
    const rules = (manifest.rules || [])
        .map((rule) => (rule === '{schedulerRule}' ? (hasScheduler ? '' : manifest.schedulerRule) : rule))
        .filter((rule) => rule !== '');
    return {
        schemaVersion: 1,
        kind: 'gooddy-tool-protocol',
        instructions: [
            manifest.header,
            manifest.howToChoose,
            ...guidance,
            manifest.shortestPath,
            manifest.rulesTitle,
            ...rules,
        ].filter(Boolean),
        tools: tools.map((entry) => ({
            tool: entry.id,
            description: entry.tool?.description || '',
            inputSchema: entry.tool?.inputSchema || { type: 'object' },
        })),
    };
}

function buildToolInstructions(tools, prompts = DEFAULT_PROMPTS) {
    return JSON.stringify(buildToolManifest(tools, prompts), null, 2);
}

class ToolBlockFilter {
    constructor() {
        this.buffer = '';
        this.mode = '';
    }

    push(chunk) {
        this.buffer += chunk;
        let output = '';
        while (this.buffer) {
            if (this.mode === 'fenced') {
                const end = /(?:^|\r?\n)```/.exec(this.buffer);
                if (!end) {
                    this.buffer = this.buffer.match(/(?:\r\n|\n|\r)?`{0,2}$/)?.[0] || '';
                    return output;
                }
                this.buffer = this.buffer.slice(end.index + end[0].length);
                this.buffer = this.buffer.replace(/^\r?\n/, '');
                this.mode = '';
                continue;
            }
            if (this.mode === 'rendered') {
                const end = /(?:^|\r?\n)[ \t]*(?:Используйте код с осторожностью|Use code with caution)\.?[ \t]*(?:\r?\n|$)/i.exec(this.buffer);
                if (!end) {
                    this.buffer = this.buffer.slice(-64);
                    return output;
                }
                this.buffer = this.buffer.slice(end.index + end[0].length);
                this.mode = '';
                continue;
            }
            const fencedStart = this.buffer.toLowerCase().indexOf('```gooddy-tools');
            const renderedStart = /^[ \t]*gooddy-tools[ \t]*\r?\n/im.exec(this.buffer)?.index ?? -1;
            const start = fencedStart >= 0 && (renderedStart < 0 || fencedStart < renderedStart) ? fencedStart : renderedStart;
            if (start < 0) {
                const safe = this.buffer.length - 64;
                if (safe <= 0) break;
                output += this.buffer.slice(0, safe);
                this.buffer = this.buffer.slice(safe);
                break;
            }
            output += this.buffer.slice(0, start);
            if (start === fencedStart) {
                this.buffer = this.buffer.slice(start + '```gooddy-tools'.length);
                this.mode = 'fenced';
            } else {
                this.buffer = this.buffer.slice(renderedStart).replace(/^[ \t]*gooddy-tools[ \t]*\r?\n/i, '');
                this.mode = 'rendered';
            }
        }
        return output;
    }

    finish() {
        if (this.mode) {
            this.buffer = '';
            this.mode = '';
            return '';
        }
        const output = this.buffer;
        this.buffer = '';
        return output;
    }
}

module.exports = { parseToolCalls, validateToolArguments, buildToolManifest, buildToolInstructions, ToolBlockFilter };
