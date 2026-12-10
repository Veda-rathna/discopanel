// Client-only Monaco setup. Import this module ONLY through loadMonaco() in
// ./loader.ts so that Monaco (several MB plus its web workers) is code-split
// into a lazily loaded chunk and is never bundled into the SSR build.
import * as monaco from 'monaco-editor';
import editorWorker from 'monaco-editor/esm/vs/editor/editor.worker?worker';
import jsonWorker from 'monaco-editor/esm/vs/language/json/json.worker?worker';
import cssWorker from 'monaco-editor/esm/vs/language/css/css.worker?worker';
import htmlWorker from 'monaco-editor/esm/vs/language/html/html.worker?worker';
import tsWorker from 'monaco-editor/esm/vs/language/typescript/ts.worker?worker';

self.MonacoEnvironment = {
	getWorker(_: unknown, label: string) {
		if (label === 'json') return new jsonWorker();
		if (label === 'css' || label === 'scss' || label === 'less') return new cssWorker();
		if (label === 'html' || label === 'handlebars' || label === 'razor') return new htmlWorker();
		if (label === 'typescript' || label === 'javascript') return new tsWorker();
		return new editorWorker();
	}
};

// Pseudo JSON-like language with Go template ({{ ... }}) highlighting, used by
// the task/webhook template editors.
monaco.languages.register({ id: 'json-template' });
monaco.languages.setLanguageConfiguration('json-template', {
	brackets: [
		['{', '}'],
		['[', ']']
	],
	autoClosingPairs: [
		{ open: '{', close: '}' },
		{ open: '[', close: ']' },
		{ open: '"', close: '"' }
	],
	surroundingPairs: [
		{ open: '{', close: '}' },
		{ open: '[', close: ']' },
		{ open: '"', close: '"' }
	]
});
monaco.languages.setMonarchTokensProvider('json-template', {
	defaultToken: '',
	tokenizer: {
		root: [
			[/\{\{/, { token: 'variable.template', next: '@template' }],
			[/"(?:[^"\\]|\\.)*"(?=\s*:)/, 'type'],
			[/"/, { token: 'string', next: '@string' }],
			[/-?\d+(?:\.\d+)?(?:[eE][+-]?\d+)?/, 'number'],
			[/\b(?:true|false|null)\b/, 'keyword'],
			[/[{}[\]]/, 'delimiter.bracket'],
			[/[,:]/, 'delimiter']
		],
		template: [
			[/\}\}/, { token: 'variable.template', next: '@pop' }],
			[/[^}]+/, 'variable.template'],
			[/\}/, 'variable.template']
		],
		string: [
			[/\{\{/, { token: 'variable.template', next: '@templateInString' }],
			[/[^"\\{]+/, 'string'],
			[/\\./, 'string.escape'],
			[/"/, { token: 'string', next: '@pop' }],
			[/\{/, 'string']
		],
		templateInString: [
			[/\}\}/, { token: 'variable.template', next: '@pop' }],
			[/[^}]+/, 'variable.template'],
			[/\}/, 'variable.template']
		]
	}
} as monaco.languages.IMonarchLanguage);

export { monaco };
