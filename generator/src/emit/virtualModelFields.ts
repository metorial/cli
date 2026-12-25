import type { IntrospectedType, IntrospectPayload } from '../fetch';

let definitionFields = (definition: IntrospectedType) => {
  let fields = new Set<string>();

  let visit = (node: IntrospectedType, prefix: string) => {
    for (let [name, field] of Object.entries(node.properties ?? {})) {
      let path = prefix + name;
      fields.add(path);
      visit(field, path + '.');
    }

    // Signal names are dynamic and each signal type contributes its own fields.
    for (let item of node.items ?? []) visit(item, prefix);
  };

  visit(definition, '');
  return [...fields].sort().join('\n') + '\n';
};

export let emitVirtualModelFields = ({ endpoints, types }: IntrospectPayload) => {
  let create = endpoints.find(endpoint =>
    endpoint.allPaths.some(path => path.sdkPath === 'aiGateway.virtualModels.create')
  );
  let input = types.find(type => type.id === create?.bodyId)?.type.properties?.definition;
  let output = types.find(type => type.id === create?.outputId)?.type.properties
    ?.current_version?.properties?.definition;

  if (!input?.properties || !output?.properties) {
    throw new Error('Missing virtual model definition in the create request or response.');
  }

  let fields = definitionFields(input);
  if (fields !== definitionFields(output)) {
    throw new Error(
      'Virtual model definition fields differ between the create request and response.'
    );
  }

  return fields;
};
