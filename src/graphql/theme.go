package graphql

// ThemeCSS returns the external stylesheet used to synchronize GraphiQL with
// the application theme without adding inline CSS to the document.
func ThemeCSS() string {
	return `@import url("../../../static/vendor/graphiql/graphiql.min.css") layer(components);
.graphiql-container {
  display: flex;
  flex: 1;
  min-inline-size: 0;
  max-inline-size: 100%;
  background: var(--color-bg);
  color: var(--color-text);
}
#graphql-container,
#graphiql {
  inline-size: 100%;
  min-inline-size: 0;
  max-inline-size: 100%;
  overflow: hidden;
}
#graphiql { direction: ltr; }
#graphiql * { direction: ltr !important; }
#graphiql .graphiql-container { block-size: min(70dvh, 52rem); min-block-size: 28rem; }
#graphiql .graphiql-main,
#graphiql .graphiql-plugin,
#graphiql .graphiql-editor,
#graphiql .graphiql-editors,
#graphiql .graphiql-response { min-inline-size: 0; max-inline-size: 100%; }
#graphiql .graphiql-main,
#graphiql .graphiql-plugin,
#graphiql .graphiql-sessions,
#graphiql .graphiql-session,
#graphiql .graphiql-editors,
#graphiql .graphiql-editor,
#graphiql .graphiql-response { min-inline-size: 0; max-inline-size: 100%; }
#graphiql .graphiql-main { flex: 1 1 auto; }
#graphiql .graphiql-plugin { flex: 0 1 20rem; }
#graphiql .graphiql-main,
#graphiql .graphiql-sessions,
#graphiql .graphiql-session,
#graphiql .graphiql-editors,
#graphiql .graphiql-editor,
#graphiql .graphiql-response { min-block-size: 0; }
#graphiql .graphiql-editors,
#graphiql .graphiql-editor,
#graphiql .graphiql-response { overflow: hidden; }
#graphiql .graphiql-editors.full-height { margin-top: 0; }
#graphiql .CodeMirror,
#graphiql .CodeMirror-scroll { inline-size: 100%; max-inline-size: 100%; overflow: auto; }
#graphiql .CodeMirror { overflow: hidden; }
#graphiql .graphiql-query-editor { display: flex; min-inline-size: 0; max-inline-size: 100%; overflow: hidden; }
#graphiql .graphiql-query-editor > .graphiql-toolbar { flex: 0 0 var(--tap-target); }
#graphiql .graphiql-query-editor > .CodeMirror { flex: 1 1 0; min-inline-size: 0; }
#graphiql .CodeMirror,
#graphiql .CodeMirror-scroll,
#graphiql .CodeMirror-lines,
#graphiql .CodeMirror-code { direction: ltr !important; }
#graphiql .CodeMirror-sizer,
#graphiql .CodeMirror-lines,
#graphiql .CodeMirror-code { max-inline-size: 100% !important; }
#graphiql .CodeMirror-sizer { inline-size: 100% !important; min-inline-size: 0 !important; }
#graphiql .CodeMirror-code,
#graphiql .CodeMirror-line { white-space: pre-wrap !important; overflow-wrap: anywhere; }
#graphiql .graphiql-session-header,
#graphiql .graphiql-editor-tools,
#graphiql .graphiql-editor-tool,
#graphiql .graphiql-query-editor { min-inline-size: 0; min-block-size: 0; max-inline-size: 100%; }
#graphiql .graphiql-session-header { overflow: hidden; }
#graphiql .graphiql-tab-add { flex: 0 0 var(--tap-target); }
#graphiql .graphiql-execute-button-wrapper { flex: 0 0 var(--tap-target); }
#graphiql .graphiql-editor-tools { flex-wrap: wrap; }
#graphiql .graphiql-editor-tool { overflow: auto; }
#graphiql .CodeMirror textarea { inline-size: 1px !important; max-inline-size: 1px !important; block-size: 1px !important; }
#graphiql .graphiql-logo-link { color: var(--color-text); }
#graphiql .CodeMirror-linenumber { color: var(--color-muted) !important; }
#graphiql .CodeMirror[role="textbox"] { min-inline-size: var(--tap-target); min-block-size: var(--tap-target); }
.graphiql-container * { min-inline-size: 0; }
.graphiql-container button,
.graphiql-container [role="button"],
.graphiql-container [role="tab"] { min-block-size: var(--tap-target); }
.graphiql-container .toolbar,
.graphiql-container .toolbar > *,
.graphiql-container .editor,
.graphiql-container .result-window,
.graphiql-container .docExplorerWrap,
.graphiql-container .docExplorerShow { max-inline-size: 100%; }
.graphiql-container .CodeMirror,
.graphiql-container .result-window {
  background: var(--color-bg);
  color: var(--color-text);
}
.graphiql-container .CodeMirror-gutters,
.graphiql-container .toolbar {
  background: var(--color-bg-secondary);
  border-color: var(--color-border);
}
.graphiql-container .CodeMirror pre,
.graphiql-container .CodeMirror-line,
.graphiql-container .CodeMirror-line span { color: var(--color-text); }
.graphiql-container .CodeMirror .cm-comment { color: var(--color-muted); }
.graphiql-container .CodeMirror .cm-keyword,
.graphiql-container .CodeMirror .cm-atom,
.graphiql-container .CodeMirror .cm-number { color: var(--color-primary); }
.graphiql-container .CodeMirror .cm-property,
.graphiql-container .CodeMirror .cm-string { color: var(--color-success); }
.graphiql-container .CodeMirror .cm-def,
.graphiql-container .CodeMirror .cm-attribute { color: var(--color-info-text); }
.graphiql-container button,
.graphiql-container select,
.graphiql-container input {
  background: var(--color-bg-hover);
  color: var(--color-text);
  border-color: var(--color-border);
}
.graphiql-container .execute-button {
  background: var(--color-success);
  color: var(--color-on-primary);
  min-inline-size: var(--tap-target);
  min-block-size: var(--tap-target);
}
#graphiql .graphiql-container button,
#graphiql .graphiql-container [role="button"],
#graphiql .graphiql-container [role="tab"] { min-inline-size: var(--tap-target); min-block-size: var(--tap-target); }
#graphiql .graphiql-container .graphiql-execute-button,
#graphiql .graphiql-container .graphiql-toolbar-button { inline-size: var(--tap-target); block-size: var(--tap-target); }
#graphiql .graphiql-container .graphiql-tab-add { inline-size: var(--tap-target); block-size: var(--tap-target); }
.graphiql-container .toolbar-button { color: var(--color-text); }
@media (max-width: 767px) {
  #graphiql .graphiql-container { block-size: auto; min-block-size: max(100dvh, 64rem); }
  #graphiql .graphiql-main { flex-direction: column; }
  #graphiql .graphiql-sidebar { flex: 0 0 var(--size-xl); inline-size: var(--size-xl); min-inline-size: var(--size-xl); }
  #graphiql .graphiql-session { flex-direction: column; }
  #graphiql .graphiql-editors { flex: 1 1 32rem; min-block-size: 32rem; }
  #graphiql .graphiql-query-editor { flex: 1 1 auto; min-block-size: 16rem; }
  #graphiql .graphiql-editor-tools { flex: 0 0 auto; }
  #graphiql .graphiql-editor-tool { max-block-size: 16rem; }
  #graphiql .graphiql-response { flex: 1 1 24rem; min-block-size: 24rem; }
  #graphiql .graphiql-plugin { flex: 0 1 auto; max-block-size: 12rem; border-left: 0; border-top: 1px solid var(--color-border); }
  #graphiql .graphiql-sessions { inline-size: 100%; margin-inline: 0; }
}
@media (min-width: 768px) {
  .graphiql-container button,
  .graphiql-container [role="button"],
  .graphiql-container [role="tab"] { min-block-size: var(--size-sm); }
}`
}
