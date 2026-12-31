import { Providers } from "@amber/components/storybook";
import { definePreviewConfig } from "@amber/storybook-config";
import ACPContextDecorator from "./ACPContextDecorator.svelte";
import ElicitationDecorator from "./ElicitationDecorator.svelte";
import "./globals.css";

const preview = definePreviewConfig({
  decorators: [
    () => ({
      Component: ACPContextDecorator,
    }),
    (_, { parameters }) => ({
      Component: ElicitationDecorator,
      props: {
        pendingElicitationIds: parameters.elicitation?.pendingElicitationIds ?? [],
      },
    }),
    () => ({ Component: Providers }),
  ],
});

export default preview;
