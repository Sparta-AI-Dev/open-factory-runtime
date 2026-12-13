# Wait for a human

From this directory run `ofr run "Plan a feature"`. Note the waiting ID.
Use `ofr resume ID --answer revise` to repeat design, then `ofr resume ID --answer approve` to run the engineer. `ofr runs ID --logs` shows the decisions.

The gate vocabulary in this example is pipe-separated. The decision is matched to the exact string `gate-name: answer` on an outgoing edge. Use `ofr cancel ID` to stop instead. Keep the same checkout, config and factory definition across invocations.
