package migration

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const sampleFMP26LayoutAndScriptXML = `<?xml version="1.0" encoding="UTF-8"?>
<FMSaveAsXML version="2.3.0.0" Source="26.0.2" File="F4B_LayoutSample.fmp12" locale="English" Has_DDR_INFO="True">
	<Structure membercount="1">
		<AddAction membercount="4">
			<BaseTableCatalog membercount="1">
				<BaseTable id="129" name="Visits"></BaseTable>
			</BaseTableCatalog>
			<TableOccurrenceCatalog membercount="1">
				<TableOccurrence id="1065089" name="Visits" type="Local">
					<BaseTableSourceReference type="BaseTableReference">
						<BaseTableReference id="129" name="Visits"></BaseTableReference>
					</BaseTableSourceReference>
				</TableOccurrence>
			</TableOccurrenceCatalog>
			<FieldsForTables membercount="1">
				<FieldCatalog>
					<BaseTableReference id="129" name="Visits"></BaseTableReference>
					<ObjectList membercount="4">
						<Field id="1" name="VisitID" fieldtype="Normal" datatype="Number"></Field>
						<Field id="2" name="Site" fieldtype="Normal" datatype="Text"></Field>
						<Field id="3" name="City" fieldtype="Normal" datatype="Text"></Field>
						<Field id="4" name="Amount" fieldtype="Normal" datatype="Number"></Field>
					</ObjectList>
				</FieldCatalog>
			</FieldsForTables>
			<LayoutCatalog membercount="1">
				<Layout id="1" name="Visits" width="1024">
					<TableOccurrenceReference id="1065089" name="Visits"></TableOccurrenceReference>
					<PartsList membercount="1">
						<Part type="Body" kind="4">
							<Definition type="Body" size="500"></Definition>
							<ObjectList membercount="3">
								<LayoutObject id="3" type="Edit Box" name="city_field" kind="1">
									<UUID>11111111-1111-1111-1111-111111111113</UUID>
									<Bounds top="20" left="20" bottom="40" right="200"></Bounds>
									<Field>
										<FieldReference id="3" name="City" repetition="1">
											<TableOccurrenceReference id="1065089" name="Visits"></TableOccurrenceReference>
										</FieldReference>
									</Field>
									<Tooltip>
										<Calculation><Text><![CDATA["Visit to " & Visits::City]]></Text></Calculation>
									</Tooltip>
								</LayoutObject>
								<LayoutObject id="6" type="Web Viewer" name="website" kind="13">
									<UUID>6C8DDB47-7147-4538-A29A-35F9E1692927</UUID>
									<Bounds top="150" left="20" bottom="450" right="620"></Bounds>
									<External type="WEBV" name="Web Viewer" index="0">
										<WebViewer>
											<ParameterValues membercount="1">
												<Parameter id="0">
													<Calculation>
														<Text><![CDATA["https://example.org/sites/" & GetAsURLEncoded ( Visits::Site )]]></Text>
													</Calculation>
												</Parameter>
											</ParameterValues>
										</WebViewer>
									</External>
								</LayoutObject>
								<LayoutObject id="7" type="Chart" name="amount_chart" kind="13">
									<UUID>4F809961-139C-F04A-9BCA-72D268C62A7A</UUID>
									<Bounds top="92" left="137" bottom="292" right="537"></Bounds>
									<External type="CHRT" name="Chart" index="0">
										<Chart>
											<Title>
												<Text><Calculation><Text><![CDATA["Amount by city"]]></Text></Calculation></Text>
											</Title>
											<SeriesSource source="Current Found Set">
												<ShowRecordGroupDataWhenSorted>True</ShowRecordGroupDataWhenSorted>
											</SeriesSource>
											<ChartSeries>
												<XSeriesList>
													<Series>
														<Value><Calculation><Text><![CDATA[Visits::City]]></Text></Calculation></Value>
														<Title><Text></Text></Title>
													</Series>
												</XSeriesList>
												<YSeriesList>
													<Series>
														<Value><Calculation><Text><![CDATA[Visits::Amount]]></Text></Calculation></Value>
														<Title><Text><Calculation><Text><![CDATA["Série 1"]]></Text></Calculation></Text></Title>
													</Series>
												</YSeriesList>
											</ChartSeries>
											<Visual>
												<Type>Column</Type>
												<ShowDataPoints pieShowPercent="False" pieShowActual="False" value="False"></ShowDataPoints>
											</Visual>
											<VisualExtension>
												<SeriesColor>
													<Color>#3879A3FF</Color>
													<Color>#D89241FF</Color>
												</SeriesColor>
											</VisualExtension>
											<Legend style="None"></Legend>
											<ChartAxis>
												<XAxisList>
													<Axis><Title><Text><Calculation><Text><![CDATA["City"]]></Text></Calculation></Text></Title></Axis>
												</XAxisList>
												<YAxisList>
													<Axis><Title><Text><Calculation><Text><![CDATA["Amount"]]></Text></Calculation></Text></Title></Axis>
												</YAxisList>
											</ChartAxis>
										</Chart>
									</External>
								</LayoutObject>
							</ObjectList>
						</Part>
					</PartsList>
				</Layout>
			</LayoutCatalog>
			<ScriptCatalog membercount="1">
				<Script id="1" name="Update Web Viewer"></Script>
				<Script id="2" name="MAJ Web Viewer FR"></Script>
			</ScriptCatalog>
			<StepsForScripts membercount="2">
				<Script>
					<ScriptReference id="1" name="Update Web Viewer"></ScriptReference>
					<ObjectList membercount="1">
						<Step id="146" name="Set Web Viewer" enable="True">
							<ParameterValues membercount="3">
								<Parameter type="Object">
									<Object><Calculation><Text><![CDATA["website"]]></Text></Calculation></Object>
								</Parameter>
								<Parameter type="Action">
									<Action value="Go to URL"></Action>
								</Parameter>
								<Parameter type="URL">
									<URL><Calculation><Text><![CDATA["https://example.org/sites/" & GetAsURLEncoded ( Visits::Site )]]></Text></Calculation></URL>
								</Parameter>
							</ParameterValues>
						</Step>
					</ObjectList>
				</Script>
				<Script>
					<ScriptReference id="2" name="MAJ Web Viewer FR"></ScriptReference>
					<ObjectList membercount="1">
						<Step id="146" name="Définir Web Viewer" enable="True">
							<ParameterValues membercount="2">
								<Parameter type="Object">
									<Object><Calculation><Text><![CDATA["website"]]></Text></Calculation></Object>
								</Parameter>
								<Parameter type="Action">
									<Action value="Reset"></Action>
								</Parameter>
							</ParameterValues>
						</Step>
					</ObjectList>
				</Script>
			</StepsForScripts>
		</AddAction>
	</Structure>
</FMSaveAsXML>`

func TestMigrateWebViewerChartAndSetWebViewer(t *testing.T) {
	result, err := AnalyzeAndConvert(MigrationRequest{
		DesignXML:      sampleFMP26LayoutAndScriptXML,
		TargetDatabase: "visits_db",
	})
	require.NoError(t, err)

	assert.Empty(t, result.Report.Unsupported, "unexpected unsupported items: %+v", result.Report.Unsupported)
	require.Len(t, result.Bundle.Layouts, 1)
	layout := result.Bundle.Layouts[0]
	rawObjs := layout.Definition["objects"].([]map[string]interface{})
	require.Len(t, rawObjs, 3)

	// Field with calculated tooltip
	assert.Contains(t, rawObjs[0]["tooltip_formula"], "city")

	// Web Viewer
	wv := rawObjs[1]
	assert.Equal(t, "web_viewer", wv["type"])
	assert.Equal(t, "website", wv["name"])
	assert.Contains(t, wv["url_formula"], "GetAsURLEncoded")
	assert.Contains(t, wv["url_formula"], "site")

	// Chart
	ch := rawObjs[2]
	assert.Equal(t, "chart", ch["type"])
	assert.Equal(t, "amount_chart", ch["name"])
	cfg := ch["chart_config"].(map[string]interface{})
	assert.Equal(t, "column", cfg["chart_type"])
	assert.Equal(t, "found_set", cfg["data_source"])
	assert.Equal(t, true, cfg["summarize_groups"])
	assert.Equal(t, "Amount by city", cfg["title"])
	assert.Equal(t, "City", cfg["x_axis_title"])
	assert.Equal(t, "Amount", cfg["y_axis_title"])
	assert.Equal(t, "city", cfg["category_field"])
	assert.Equal(t, false, cfg["show_legend"])
	series := cfg["series"].([]interface{})
	require.Len(t, series, 1)
	s0 := series[0].(map[string]interface{})
	assert.Equal(t, "amount", s0["field"])
	assert.Equal(t, "Série 1", s0["label"])
	assert.Equal(t, "#3879A3", s0["color"])

	// Set Web Viewer step (146) - English and French
	require.Len(t, result.Bundle.Scripts, 2)
	require.Len(t, result.Bundle.Scripts[0].Steps, 1)
	st := result.Bundle.Scripts[0].Steps[0]
	assert.Equal(t, "Set Web Viewer", st.StepType)
	assert.True(t, st.IsEnabled)
	assert.Equal(t, "go_to_url", st.Params["action"])
	assert.Equal(t, `"website"`, st.Params["object_name"])
	assert.Contains(t, st.Params["url"], "site")

	require.Len(t, result.Bundle.Scripts[1].Steps, 1)
	stFr := result.Bundle.Scripts[1].Steps[0]
	assert.Equal(t, "Set Web Viewer", stFr.StepType)
	assert.Equal(t, "reset", stFr.Params["action"])
	assert.Equal(t, `"website"`, stFr.Params["object_name"])
}

func TestMigrateEmptyChartFromFMDeveloperToolWarns(t *testing.T) {
	xml := `<?xml version="1.0" encoding="UTF-8"?>
<FMSaveAsXML version="2.3.0.0" Source="26.0.2" locale="English" Has_DDR_INFO="True">
	<Structure membercount="1">
		<AddAction membercount="4">
			<BaseTableCatalog membercount="1"><BaseTable id="129" name="Visits"></BaseTable></BaseTableCatalog>
			<TableOccurrenceCatalog membercount="1">
				<TableOccurrence id="1065089" name="Visits" type="Local">
					<BaseTableSourceReference type="BaseTableReference"><BaseTableReference id="129" name="Visits"></BaseTableReference></BaseTableSourceReference>
				</TableOccurrence>
			</TableOccurrenceCatalog>
			<FieldsForTables membercount="1">
				<FieldCatalog>
					<BaseTableReference id="129" name="Visits"></BaseTableReference>
					<ObjectList membercount="1"><Field id="1" name="VisitID" fieldtype="Normal" datatype="Number"></Field></ObjectList>
				</FieldCatalog>
			</FieldsForTables>
			<LayoutCatalog membercount="1">
				<Layout id="1" name="Visits">
					<TableOccurrenceReference id="1065089" name="Visits"></TableOccurrenceReference>
					<PartsList membercount="1">
						<Part type="Body">
							<Definition size="300"></Definition>
							<ObjectList membercount="1">
								<LayoutObject id="7" type="Chart" name="">
									<Bounds top="10" left="10" bottom="210" right="410"></Bounds>
									<External type="CHRT" name="Chart"><Chart></Chart></External>
								</LayoutObject>
							</ObjectList>
						</Part>
					</PartsList>
				</Layout>
			</LayoutCatalog>
		</AddAction>
	</Structure>
</FMSaveAsXML>`
	result, err := AnalyzeAndConvert(MigrationRequest{
		DesignXML:      xml,
		TargetDatabase: "visits_db",
	})
	require.NoError(t, err)

	assert.Empty(t, result.Report.Unsupported)
	var foundWarning bool
	for _, item := range result.Report.ManualActionRequired {
		if item.Domain == "layout" && item.Category == CategoryManualActionRequired {
			assert.Contains(t, item.Detail, "FMDeveloperTool --saveAsXML")
			foundWarning = true
		}
	}
	assert.True(t, foundWarning, "expected manual action warning for empty <Chart>")
}
