FROM python:3.13-slim-bookworm
COPY requirements-kernel.txt /tmp/requirements-kernel.txt
RUN pip install --no-cache-dir -r /tmp/requirements-kernel.txt \
    && rm /tmp/requirements-kernel.txt
# libgomp нужна LightGBM. --no-deps: список полный, а nvidia-nccl (GPU) из него исключена.
COPY requirements-notebook.txt /tmp/requirements-notebook.txt
RUN apt-get update \
    && apt-get install -y --no-install-recommends libgomp1 \
    && rm -rf /var/lib/apt/lists/* \
    && pip install --no-cache-dir --no-deps -r /tmp/requirements-notebook.txt \
    && rm /tmp/requirements-notebook.txt
COPY images/jupyter_server_config.py /etc/cellestial/jupyter_server_config.py
USER 65532:65532
WORKDIR /workspace
CMD ["jupyter", "server", "--config=/etc/cellestial/jupyter_server_config.py"]
