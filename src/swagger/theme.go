package swagger

// ThemeCSS returns the external stylesheet used to synchronize Swagger UI with
// the application theme without adding inline CSS to the document.
func ThemeCSS() string {
	return `@import url("../../../static/vendor/swagger-ui/swagger-ui.css") layer(components);
.swagger-ui { background: var(--color-bg); color: var(--color-text); }
#swagger-ui .swagger-ui * { color: var(--color-text); }
.swagger-ui .topbar { display: none; }
.swagger-ui .info,
.swagger-ui .info .title,
.swagger-ui .opblock-tag,
.swagger-ui .opblock-tag small,
.swagger-ui .opblock .opblock-summary-description,
.swagger-ui .parameter__type,
.swagger-ui .parameter__deprecated,
.swagger-ui .response-col_links { color: var(--color-text); }
.swagger-ui .scheme-container,
.swagger-ui .opblock {
  background: var(--color-bg-secondary);
  border-color: var(--color-border);
}
.swagger-ui .opblock-summary { background: var(--color-bg-hover); color: var(--color-text); }
#swagger-ui .swagger-ui .opblock-summary-method { background: var(--color-primary); color: var(--color-on-primary); }
.swagger-ui .opblock-description,
.swagger-ui .markdown p,
.swagger-ui .renderedMarkdown p,
.swagger-ui .response-col_description__inner div.markdown,
.swagger-ui .parameter__in,
.swagger-ui .response-col_links,
.swagger-ui .info .base-url { color: var(--color-muted); }
.swagger-ui .info a,
.swagger-ui .markdown a,
.swagger-ui .renderedMarkdown a,
.swagger-ui .response-col_description__inner a { color: var(--color-primary); }
#swagger-ui .swagger-ui a { min-inline-size: var(--tap-target); max-inline-size: 100%; overflow-wrap: anywhere; }
.swagger-ui .url,
.swagger-ui .servers-title,
.swagger-ui .servers > label { color: var(--color-text); }
.swagger-ui table thead tr td,
.swagger-ui table thead tr th {
  color: var(--color-text);
  border-color: var(--color-border);
}
.swagger-ui .parameter__name { color: var(--color-primary); }
.swagger-ui .response-col_status { color: var(--color-success); }
.swagger-ui .response-col_status,
.swagger-ui .response-col_description { background: var(--color-bg-secondary); }
.swagger-ui small,
.swagger-ui .prop-type,
.swagger-ui .model-title,
.swagger-ui .model { color: var(--color-text); }
.swagger-ui pre,
.swagger-ui code,
.swagger-ui .highlight-code,
.swagger-ui .microlight { background: var(--color-code-bg); color: var(--color-text); }
.swagger-ui .version-pragma,
.swagger-ui .version-stamp { background: var(--color-bg-hover); color: var(--color-text); }
#swagger-ui .swagger-ui small pre,
#swagger-ui .swagger-ui .version-stamp pre { background: var(--color-bg-hover); color: var(--color-text); }
.swagger-ui input,
.swagger-ui select,
.swagger-ui textarea {
  background: var(--color-bg-hover);
  color: var(--color-text);
  border-color: var(--color-border);
}
.swagger-ui .btn {
  background: var(--color-primary);
  color: var(--color-on-primary);
}
#swagger-ui .swagger-ui button { min-inline-size: var(--tap-target); min-block-size: var(--tap-target); }
#swagger-ui .swagger-ui .models-control > span { color: var(--color-text); }
#swagger-ui .swagger-ui .btn { color: var(--color-on-primary); }
#swagger-ui .swagger-ui .btn span { color: var(--color-on-primary); }
#swagger-ui .swagger-ui .btn.execute,
#swagger-ui .swagger-ui .btn.authorize { min-block-size: var(--tap-target); }
.swagger-ui .model-box,
.swagger-ui section.models {
  background: var(--color-bg-secondary);
  border-color: var(--color-border);
}
}`
}
