#!/usr/bin/env python3
"""Genera los stubs de testdata: un encoder minimo y determinista.

El objetivo no es la correccion semantica sino ejercitar el camino real del
modulo (sesion ONNX, tensores, agrupado por largo, pooling) sin depender del
export de 570 MB de qwen3-embed ni de red.

La salida `last_hidden_state` tiene 8 dimensiones: para el token `t` de
cualquier posicion vale `[t+1, t+2, ..., t+8]`. O sea, el vector depende del
token y de la dimension, no de la posicion: dos pasajes con el mismo ultimo
token tienen el mismo vector (util para probar empates) y dos con distinto
ultimo token lo tienen (util para probar el orden y la normalizacion).

El pooling `last_token` del modulo toma la ultima fila y la normaliza, asi que
un vector con entradas positivas distintas produce una direccion distinta por
token: eso es lo que permite afirmar que el modulo lee el final de la
secuencia.

Se generan dos modelos:

  stub_embedder.onnx         -> salida `last_hidden_state` (el que el modulo
                                 busca) y las tres entradas que el modulo
                                 arma: input_ids, attention_mask y
                                 position_ids.
  stub_embedder_nohidden.onnx -> la misma red con la salida renombrada a
                                 `hidden`: sirve para el camino de error de
                                 NewORT, que exige `last_hidden_state`.

Uso:  python3 generate_stub_embedder.py
Salida: stub_embedder.onnx y stub_embedder_nohidden.onnx (en el mismo directorio)
"""

from pathlib import Path

import numpy as np
import onnx
from onnx import TensorProto, helper, numpy_helper

DIMS = 8


def build(output_name: str):
    input_ids = helper.make_tensor_value_info(
        "input_ids", TensorProto.INT64, ["batch", "seq"]
    )
    attention_mask = helper.make_tensor_value_info(
        "attention_mask", TensorProto.INT64, ["batch", "seq"]
    )
    position_ids = helper.make_tensor_value_info(
        "position_ids", TensorProto.INT64, ["batch", "seq"]
    )
    hidden = helper.make_tensor_value_info(
        output_name, TensorProto.FLOAT, ["batch", "seq", DIMS]
    )

    nodes = [
        helper.make_node("Cast", ["input_ids"], ["ids_f32"], to=TensorProto.FLOAT),
        helper.make_node("Unsqueeze", ["ids_f32", "axes"], ["ids_exp"]),
        helper.make_node("Tile", ["ids_exp", "repeats"], ["ids_tiled"]),
        helper.make_node("Add", ["ids_tiled", "offsets"], [output_name]),
    ]

    inits = [
        numpy_helper.from_array(np.array([2], dtype=np.int64), "axes"),
        numpy_helper.from_array(np.array([1, 1, DIMS], dtype=np.int64), "repeats"),
        numpy_helper.from_array(
            np.arange(1, DIMS + 1, dtype=np.float32), "offsets"
        ),
    ]

    graph = helper.make_graph(
        nodes,
        "stub_embedder",
        [input_ids, attention_mask, position_ids],
        [hidden],
        initializer=inits,
    )
    model = helper.make_model(
        graph,
        producer_name="argos-testdata",
        opset_imports=[helper.make_opsetid("", 13)],
    )
    model.ir_version = 8
    onnx.checker.check_model(model)
    return model


def main() -> None:
    here = Path(__file__).parent
    for name, output in (
        ("stub_embedder.onnx", "last_hidden_state"),
        ("stub_embedder_nohidden.onnx", "hidden"),
    ):
        model = build(output)
        out = here / name
        onnx.save(model, out)
        print(f"wrote {out} ({out.stat().st_size} bytes)")


if __name__ == "__main__":
    main()
