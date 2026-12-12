import type { Component, ReactElement, ReactNode } from "react";

type SwaggerReact = Pick<typeof import("react"), "Children" | "cloneElement" | "isValidElement">;
type SwaggerControl = new (...args: never[]) => Component & { render(): ReactNode };

type Labels = {
  authorize: string;
  tryOut: string;
  cancel: string;
  reset: string;
  execute: string;
};

/** Translate the pinned Swagger UI controls through its component plug-in API.
 * Keep the original buttons, handlers, validation and authorization popup.
 */
export function translateSwaggerControls(labels: Labels) {
  const copy = new Map([
    ["Authorize", labels.authorize],
    ["Try it out", labels.tryOut],
    ["Cancel", labels.cancel],
    ["Reset", labels.reset],
    ["Execute", labels.execute],
  ]);
  return ({ React }: { React: SwaggerReact }) => {
    function translate(node: ReactNode): ReactNode {
      if (typeof node === "string") return copy.get(node.trim()) ?? node;
      if (!React.isValidElement(node) || typeof node.type !== "string") return node;
      const element = node as ReactElement<{ children?: ReactNode }>;
      if (element.props.children == null) return node;
      return React.cloneElement(element, undefined, React.Children.map(element.props.children, translate));
    }

    const localize = (Original: SwaggerControl) =>
      class extends Original {
        render() {
          return translate(super.render());
        }
      };

    return { wrapComponents: { authorizeBtn: localize, TryItOutButton: localize, execute: localize } };
  };
}
